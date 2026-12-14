package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"clara/internal/agentfs"
	"clara/internal/db/entstore"
	"clara/internal/id"
	"clara/internal/pdfrender"
	"clara/pkg/model"
	"clara/pkg/tool"
)

const (
	pdfReadToolName   = "pdf_read"
	pdfInfoToolName   = "pdf_info"
	pdfPageToolName   = "pdf_page"
	maxPDFSourceBytes = 32 << 20
	pdfRenderBudget   = 20
	pdfDefaultWidth   = 1200
	pdfMinWidth       = 800
)

func (v *imageViewSession) pdfReadTool(tasks *tool.TaskScope) tool.Tool {
	type input struct {
		Path     string `json:"path" description:"PDF path in the Cloud workspace."`
		Question string `json:"question,omitempty" description:"What to inspect, including any requested page numbers or ranges."`
	}
	return tool.Func(tool.Definition{
		Name: pdfReadToolName, Description: "Built-in PDF-only visual fallback. Read a PDF when document recognition is unavailable, incomplete or fails, or inspect figures and layout. Returns a report with page references.",
		Effects: []tool.Effect{tool.EffectRead}, Timeout: 10 * time.Minute,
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
		defer func() {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_ = tasks.CloseTask(cleanup, task.ID)
		}()
		result, err := tasks.Wait(ctx, task.ID, 9*time.Minute)
		if err != nil {
			return tool.Result{}, err
		}
		if result.Error != "" {
			return tool.ErrorResult(result.Error), nil
		}
		return tool.TextResult(result.Result), nil
	})
}

func (v *imageViewSession) pdfTools(pageRenders *atomic.Int32) []tool.Tool {
	type infoInput struct {
		Path string `json:"path" description:"Path of the PDF in the Cloud workspace."`
	}
	info := tool.Func(tool.Definition{
		Name: pdfInfoToolName, Description: "Get the total page count of a PDF before choosing which pages to inspect.",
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
		Page  int    `json:"page" description:"Page number to inspect, starting at 1."`
		Width int    `json:"width,omitempty" description:"Maximum width in pixels, from 800 to 2048. Omit for 1200."`
	}
	page := tool.Func(tool.Definition{
		Name: pdfPageToolName, Description: "Render one PDF page for visual inspection. Use pdf_info to find the page count and render only the pages needed for the task.",
		Effects: []tool.Effect{tool.EffectRead},
	}, func(ctx context.Context, in pageInput) (tool.Result, error) {
		if in.Page < 1 {
			return tool.ErrorResult("PDF page numbers start at 1."), nil
		}
		width := in.Width
		if width == 0 {
			width = pdfDefaultWidth
		}
		if width < pdfMinWidth || width > pdfrender.MaxDimension {
			return tool.ErrorResult(fmt.Sprintf("PDF render width must be between %d and %d pixels.", pdfMinWidth, pdfrender.MaxDimension)), nil
		}
		if pageRenders.Add(1) > pdfRenderBudget {
			pageRenders.Add(-1)
			return tool.ErrorResult(fmt.Sprintf("The PDF page render budget for this run is exhausted (%d pages).", pdfRenderBudget)), nil
		}
		source, err := v.readPDFSource(ctx, in.Path)
		if err != nil {
			pageRenders.Add(-1)
			return pdfToolError(ctx, err)
		}
		return v.renderPDFPage(ctx, source, in.Page, width)
	})
	return []tool.Tool{info, page}
}

func (v *imageViewSession) readPDFSource(ctx context.Context, path string) (agentfs.FileSource, error) {
	source, err := v.files.ReadFileSource(entstore.WithoutDebugLogging(ctx), path, maxPDFSourceBytes)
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
	rendered, err := pdfrender.RenderPage(ctx, source.Data, page, width, pdfrender.MaxDimension)
	if err != nil {
		return pdfToolError(ctx, err)
	}
	source.Data = nil
	view := imageViewResult{
		source: source, page: page, width: rendered.Width, height: rendered.Height,
		part: model.FilePart{Filename: fmt.Sprintf("page-%d.jpg", page), MediaType: "image/jpeg", Data: rendered.JPEG},
	}
	if len(rendered.JPEG) > imageViewCacheBytes || rendered.Width*rendered.Height > inputImageViewPixels {
		image, err := normalizeInputImage(rendered.JPEG, view.part.Filename, view.part.MediaType)
		if err != nil || len(image.Data) > imageViewCacheBytes {
			return tool.ErrorResult("The rendered PDF page could not fit within the image limits."), nil
		}
		view.part.Data, view.part.MediaType = image.Data, image.MIME
		view.width, view.height = image.Width, image.Height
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
