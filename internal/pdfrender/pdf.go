// Package pdfrender inspects and rasterizes PDF pages with embedded PDFium.
package pdfrender

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/jpeg"
	"sync"
	"time"

	"github.com/klippa-app/go-pdfium"
	"github.com/klippa-app/go-pdfium/references"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/webassembly"
	"github.com/tetratelabs/wazero"
)

const (
	MaxDimension   = 2048
	jpegQuality    = 85
	workerTimeout  = 30 * time.Second
	maxPoolWorkers = 2
)

// PageImage contains one JPEG and its source document's page count.
type PageImage struct {
	JPEG   []byte
	Width  int
	Height int
	Pages  int
}

var pdfPool = sync.OnceValues(func() (pdfium.Pool, error) {
	return webassembly.Init(webassembly.Config{
		MinIdle:  1,
		MaxIdle:  1,
		MaxTotal: maxPoolWorkers,
		FSConfig: wazero.NewFSConfig(),
	})
})

// PageCount reads the number of pages in a PDF.
func PageCount(ctx context.Context, data []byte) (int, error) {
	return withDocument(ctx, data, func(_ pdfium.Pdfium, _ references.FPDF_DOCUMENT, count int) (int, error) {
		return count, nil
	})
}

// RenderPage renders a 1-based PDF page as a JPEG that fits within width and height.
func RenderPage(ctx context.Context, data []byte, page, width, height int) (PageImage, error) {
	if page < 1 {
		return PageImage{}, errors.New("PDF page numbers start at 1")
	}
	if width < 1 || height < 1 || max(width, height) > MaxDimension {
		return PageImage{}, fmt.Errorf("PDF image dimensions must be between 1 and %d pixels", MaxDimension)
	}
	return withDocument(ctx, data, func(instance pdfium.Pdfium, document references.FPDF_DOCUMENT, count int) (PageImage, error) {
		if page > count {
			return PageImage{}, fmt.Errorf("PDF page %d is out of range: the document contains %d pages", page, count)
		}
		rendered, err := instance.RenderPageInPixels(&requests.RenderPageInPixels{
			Page:   requests.Page{ByIndex: &requests.PageByIndex{Document: document, Index: page - 1}},
			Width:  width,
			Height: height,
		})
		if err != nil {
			return PageImage{}, fmt.Errorf("render PDF page %d: %w", page, err)
		}
		defer rendered.Cleanup()
		if err := ctx.Err(); err != nil {
			return PageImage{}, err
		}
		result := rendered.Result
		var encoded bytes.Buffer
		if err := jpeg.Encode(&encoded, result.RenderedImage, &jpeg.Options{Quality: jpegQuality}); err != nil {
			return PageImage{}, fmt.Errorf("encode PDF page %d: %w", page, err)
		}
		return PageImage{JPEG: encoded.Bytes(), Width: result.Width, Height: result.Height, Pages: count}, nil
	})
}

func withDocument[T any](ctx context.Context, data []byte, use func(pdfium.Pdfium, references.FPDF_DOCUMENT, int) (T, error)) (T, error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	pool, err := pdfPool()
	if err != nil {
		return zero, fmt.Errorf("start the PDF engine: %w", err)
	}
	acquire, cancel := context.WithTimeout(ctx, workerTimeout)
	instance, err := pool.GetInstanceWithContext(acquire)
	cancel()
	if err != nil {
		return zero, fmt.Errorf("acquire a PDF worker: %w", err)
	}
	defer func() { _ = instance.Close() }()
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	opened, err := instance.OpenDocument(&requests.OpenDocument{File: &data})
	if err != nil {
		return zero, fmt.Errorf("open the PDF: %w", err)
	}
	defer func() {
		_, _ = instance.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: opened.Document})
	}()
	count, err := instance.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: opened.Document})
	if err != nil {
		return zero, fmt.Errorf("read the PDF page count: %w", err)
	}
	if count.PageCount < 1 {
		return zero, errors.New("the PDF contains no readable pages")
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	result, err := use(instance, opened.Document, count.PageCount)
	if canceled := ctx.Err(); canceled != nil {
		return zero, canceled
	}
	return result, err
}
