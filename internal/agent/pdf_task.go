package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"clara/internal/agentfs"
	"clara/internal/pdfrender"
	store "clara/internal/store/cloud"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool"
	"clara/pkg/util/id"
)

const (
	pdfReadToolName = "pdf_read"
	pdfInfoToolName = "pdf_info"
	pdfPageToolName = "pdf_page"
	pdfDefaultWidth = 1200
)

func (v *imageViewSession) pdfReadTool(tasks tool.TaskBackend) tool.Tool {
	type input struct {
		Path     string `json:"path" description:"PDF path in the Cloud workspace."`
		Question string `json:"question,omitempty" description:"What to inspect, including any requested page numbers or ranges."`
	}
	return tool.Func(tool.Definition{
		Name: pdfReadToolName, OutputSchema: tool.TextSchema(), Description: "Built-in PDF-only visual fallback. Read a PDF when document recognition is unavailable, incomplete or fails, or inspect figures and layout. Returns a report with page references or a running PDF task ID to resume in codemode with await tools.wait_agent({target: id}).",
		Effects: []tool.Effect{tool.EffectRead}, TaskWait: true,
	}, func(ctx context.Context, in input) (tool.Result, error) {
		source, err := v.readPDFSource(ctx, in.Path)
		if err != nil {
			return pdfToolError(ctx, err)
		}
		pages, err := pdfrender.PageCount(ctx, source.Data)
		if err != nil {
			return pdfToolError(ctx, err)
		}
		if strings.TrimSpace(in.Question) == "" {
			in.Question = "Summarize the relevant text, tables and figures."
		}
		task, err := tasks.Spawn(ctx, tool.TaskSpec{
			Name: id.New("pdf"), Role: string(pdfRole), DisplayName: "PDF",
			Message: fmt.Sprintf("Read the PDF at %q (%d pages). %s", source.Canonical, pages, in.Question),
		})
		if err != nil {
			return tool.Result{}, err
		}
		result, err := tasks.Wait(ctx, task.ID, core.ToolLimitsFrom(ctx).TaskWait)
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			return tool.TextResult(fmt.Sprintf("PDF task %s is still running. Continue in codemode with return await tools.wait_agent({target: %q}). To cancel, use await tools.close_agent({target: %q}).", task.ID, task.ID, task.ID)), nil
		}
		defer func() {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_ = tasks.CloseTask(cleanup, task.ID)
		}()
		if err != nil {
			return tool.Result{}, err
		}
		if result.Error != "" {
			return tool.ErrorResult(result.Error), nil
		}
		report := tool.TextResult(result.Result)
		report.Paged = true // The task scope already paginates child reports.
		return report, nil
	})
}

func (v *imageViewSession) pdfTools() []tool.Tool {
	type infoInput struct {
		Path string `json:"path" description:"Path of the PDF in the Cloud workspace."`
	}
	info := tool.Func(tool.Definition{
		Name: pdfInfoToolName, OutputSchema: tool.TextSchema(), Description: "Get the total page count of a PDF before choosing which pages to inspect.",
		Effects: []tool.Effect{tool.EffectRead},
	}, func(ctx context.Context, in infoInput) (tool.Result, error) {
		source, err := v.readPDFSource(ctx, in.Path)
		if err != nil {
			return pdfToolError(ctx, err)
		}
		pages, err := pdfrender.PageCount(ctx, source.Data)
		if err != nil {
			return pdfToolError(ctx, err)
		}
		return tool.TextResult(fmt.Sprintf("PDF pages: %d.", pages)), nil
	})
	type pageInput struct {
		Path  string `json:"path" description:"Path of the PDF in the Cloud workspace."`
		Page  int    `json:"page" minimum:"1" description:"Page number to inspect, starting at 1."`
		Width int    `json:"width,omitempty" minimum:"0" description:"Requested maximum width in pixels. Omit to use the default."`
	}
	page := tool.Func(tool.Definition{
		Name: pdfPageToolName, OutputSchema: imageReferenceSchema, Description: "Render one PDF page for visual inspection. Use pdf_info to find the page count. Call image(await tools.pdf_page({path, page})) for each page needed." + v.limits.description(),
		Effects: []tool.Effect{tool.EffectRead},
	}, func(ctx context.Context, in pageInput) (tool.Result, error) {
		if in.Page < 1 {
			return tool.ErrorResult("PDF page numbers start at 1."), nil
		}
		width := in.Width
		if width == 0 {
			width = min(pdfDefaultWidth, v.limits.ImageEdge)
		}
		if edge := v.limits.ImageEdge; width < 1 || width > edge {
			return tool.ErrorResult(fmt.Sprintf("PDF render width must be between 1 and %d pixels.", edge)), nil
		}
		source, err := v.readPDFSource(ctx, in.Path)
		if err != nil {
			return pdfToolError(ctx, err)
		}
		return v.renderPDFPage(ctx, source, in.Page, width)
	})
	return []tool.Tool{info, page}
}

func (v *imageViewSession) readPDFSource(ctx context.Context, path string) (agentfs.FileSource, error) {
	source, err := v.files.ReadFileSource(store.WithoutDebugLogging(ctx), path, 0)
	if errors.Is(err, agentfs.ErrFileSourceTooLarge) {
		return agentfs.FileSource{}, fmt.Errorf("PDF size limit exceeded: %w", err)
	}
	if err != nil {
		return agentfs.FileSource{}, errors.New("The PDF could not be opened. Check the path and your access.")
	}
	if source.Sensitive {
		v.privateUsed.Store(true)
	}
	return source, nil
}

func (v *imageViewSession) renderPDFPage(ctx context.Context, source agentfs.FileSource, page, width int) (tool.Result, error) {
	rendered, err := pdfrender.RenderPage(ctx, source.Data, page, width, v.limits.ImageEdge)
	if err != nil {
		return pdfToolError(ctx, err)
	}
	source.Data = nil
	view := imageViewResult{
		source: source, page: page, dimensions: fmt.Sprintf("%dx%d", rendered.Width, rendered.Height),
		part: model.FilePart{Filename: fmt.Sprintf("page-%d.jpg", page), MediaType: "image/jpeg", Data: rendered.JPEG},
	}
	if rendered.Width*rendered.Height > v.limits.ImageOutputPixels {
		image, err := v.limits.normalize(rendered.JPEG, view.part.Filename, int64(len(rendered.JPEG)), v.files.Store.Limits().ImagePixels)
		if err != nil {
			return tool.ErrorResult("The rendered PDF page could not fit within the image limits."), nil
		}
		view.part.Data, view.part.MediaType = image.Data, image.MIME
		view.dimensions = image.Dimensions()
	}
	if err := ctx.Err(); err != nil {
		return tool.Result{}, err
	}
	return v.cacheResult(view, imageLoop, "", fmt.Sprintf("PDF page %d of %d rendered.", page, rendered.Pages)), nil
}

func pdfToolError(ctx context.Context, err error) (tool.Result, error) {
	if ctx.Err() != nil {
		return tool.Result{}, ctx.Err()
	}
	return tool.ErrorResult(err.Error()), nil
}
