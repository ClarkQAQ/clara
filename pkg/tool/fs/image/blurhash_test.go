package image

import (
	"image"
	"image/color"
	"testing"
)

// Reference vectors from the BlurHash TypeScript encoder for a 32px RGB ramp and its rotation.
func TestBlurHash(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	for y := range 32 {
		for x := range 32 {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8((31 - x) * 8), G: uint8(y * 8), B: 128, A: 255})
		}
	}
	for orientation, want := range map[int]string{
		1: "L*H2cX|_$5xGl}nkjtjHgJfjfQfj",
		6: "L*H2cXq8gco{|_odfjoK$5jtfQjt",
	} {
		if got := BlurHash(img, orientation); got != want {
			t.Fatalf("orientation %d: %s, want %s", orientation, got, want)
		}
	}
	if got := BlurHash(image.NewRGBA(image.Rect(0, 0, 1, 8)), 0); got != "L1Eyb[~qfQ~q~qoffQoffQfQfQfQ" {
		t.Fatalf("transparent pixels: %s", got)
	}
}
