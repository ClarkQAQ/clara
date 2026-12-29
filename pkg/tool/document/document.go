// Package document provides optional PDF and DOCX tools for SDK hosts.
package document

import (
	"context"
	"fmt"

	"clara/pkg/tool"
	clarafs "clara/pkg/tool/fs"
	"clara/pkg/tool/fs/office"
)

// Documents provides document tools over one filesystem.
type Documents struct {
	FS clarafs.FS
}

// New creates a document tool set.
func New(storage clarafs.FS) *Documents { return &Documents{FS: storage} }

// All returns the document read and create tools.
func (s *Documents) All() []tool.Tool {
	return []tool.Tool{s.Read(), s.Create()}
}

func (s *Documents) Read() tool.Tool {
	type input struct {
		Path string `json:"path" description:"PDF or DOCX file up to 64 MiB."`
	}
	return tool.Func(tool.Definition{
		Name: "document_read",
		Description: "Read text from a PDF or DOCX file. PDF extraction is best effort. " +
			"DOCX paragraphs and tables are returned as text.",
		OutputSchema: tool.TextSchema(),
		Effects:      []tool.Effect{tool.EffectRead}, ParallelSafe: true, OutputLimit: 512 << 10,
	}, func(ctx context.Context, in input) (tool.Result, error) {
		target, err := clarafs.ResolvePath(s.FS, in.Path)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		document, err := office.Read(ctx, s.FS, target)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		header := fmt.Sprintf("%s (%s", target, document.Kind)
		if document.Pages > 0 {
			header += fmt.Sprintf(", %d pages", document.Pages)
		}
		header += ")\n\n"
		return tool.TextResult(header + document.Text), nil
	})
}

func (s *Documents) Create() tool.Tool {
	type input struct {
		Path              string `json:"path" description:"output path ending in .pdf or .docx"`
		Title             string `json:"title,omitempty" description:"document title"`
		Content           string `json:"content" description:"document text"`
		ReadExistingFirst bool   `json:"read_existing_first,omitempty" description:"must be true to replace an existing document"`
	}
	return tool.Func(tool.Definition{
		Name: "document_create",
		Description: "Create a PDF or DOCX document from plain text. " +
			"Read an existing document before replacing it and set read_existing_first.",
		OutputSchema: tool.TextSchema(),
		Effects:      []tool.Effect{tool.EffectWrite},
	}, func(ctx context.Context, in input) (tool.Result, error) {
		target, err := clarafs.ResolvePath(s.FS, in.Path)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		if _, err := s.FS.Stat(ctx, target); err == nil && !in.ReadExistingFirst {
			return tool.ErrorResult("document exists. Read it first and set read_existing_first=true."), nil
		}
		entry, err := office.Create(ctx, s.FS, target, in.Title, in.Content)
		if err != nil {
			return tool.ErrorResult(err.Error()), nil
		}
		return tool.TextResult(fmt.Sprintf("Created %s (%d bytes).", entry.Path, entry.Size)), nil
	})
}
