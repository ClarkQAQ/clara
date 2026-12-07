package pdfrender

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"os"
	"strings"
	"testing"

	pdfiumerrors "github.com/klippa-app/go-pdfium/errors"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestRenderPDFPages(t *testing.T) {
	data := readFixture(t, "pages.pdf")
	count, err := PageCount(t.Context(), data)
	if err != nil || count != 2 {
		t.Fatalf("page count = %d, %v", count, err)
	}
	for _, tt := range []struct {
		name string
		page int
		size image.Point
	}{
		{name: "text", page: 1, size: image.Pt(1200, 720)},
		{name: "scan", page: 2, size: image.Pt(1024, 2048)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			page, err := RenderPage(t.Context(), data, tt.page, 1200, MaxDimension)
			if err != nil {
				t.Fatal(err)
			}
			bitmap, err := jpeg.Decode(bytes.NewReader(page.JPEG))
			if err != nil {
				t.Fatal(err)
			}
			if page.Pages != count || image.Pt(page.Width, page.Height) != tt.size || bitmap.Bounds().Size() != tt.size {
				t.Fatalf("page count = %d, size = %dx%d, JPEG size = %v", page.Pages, page.Width, page.Height, bitmap.Bounds().Size())
			}
			if tt.page == 1 {
				if !hasDarkPixels(bitmap) {
					t.Fatal("text was not rendered")
				}
				return
			}
			red, green, blue, _ := bitmap.At(tt.size.X/4, tt.size.Y/4).RGBA()
			if red <= 2*max(green, blue) {
				t.Fatalf("red scan quadrant was not rendered. Pixel = (%d, %d, %d)", red, green, blue)
			}
		})
	}
}

func hasDarkPixels(bitmap image.Image) bool {
	bounds := bitmap.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			red, green, blue, _ := bitmap.At(x, y).RGBA()
			if max(red, green, blue) < 32768 {
				return true
			}
		}
	}
	return false
}

func TestInvalidPDF(t *testing.T) {
	if _, err := PageCount(t.Context(), []byte("%PDF-1.4\nmalformed")); err == nil {
		t.Fatal("corrupt PDF opened successfully")
	}
	if _, err := PageCount(t.Context(), readFixture(t, "password.pdf")); !errors.Is(err, pdfiumerrors.ErrPassword) {
		t.Fatalf("password-protected PDF error = %v", err)
	}
}

func TestInvalidPDFPageRequest(t *testing.T) {
	data := readFixture(t, "pages.pdf")
	for _, tt := range []struct {
		page  int
		width int
		want  string
	}{
		{page: 0, width: 1200, want: "start at 1"},
		{page: 3, width: 1200, want: "contains 2 pages"},
		{page: 1, width: MaxDimension + 1, want: "dimensions"},
	} {
		_, err := RenderPage(t.Context(), data, tt.page, tt.width, MaxDimension)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("render page %d at width %d error = %v, want %q", tt.page, tt.width, err, tt.want)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := RenderPage(ctx, data, 1, 1200, MaxDimension); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled render error = %v", err)
	}
}
