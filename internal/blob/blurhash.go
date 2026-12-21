package blob

import (
	"image"
	"image/color"
	"math"

	imagefile "clara/pkg/tool/fs/image"
	"golang.org/x/image/draw"
)

const blurAlphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz#$%*+,-.:;=?@[]^_{|}~"

// BlurHash uses normalized coordinates. Sampling a square also handles very thin sources.
func blurHash(src image.Image, orientation int) string {
	const side, nx, ny = 32, 4, 3
	sample := image.NewRGBA(image.Rect(0, 0, side, side))
	draw.Draw(sample, sample.Bounds(), image.NewUniform(color.Gray{Y: 128}), image.Point{}, draw.Src)
	draw.ApproxBiLinear.Scale(sample, sample.Bounds(), src, src.Bounds(), draw.Over, nil)
	pixels := imagefile.Orient(sample, orientation)
	var basis [nx][side]float64
	for i := range basis {
		for x := range side {
			basis[i][x] = math.Cos(math.Pi * float64(i*x) / side)
		}
	}
	var factors [nx * ny][3]float64
	for y := range side {
		for x := range side {
			r, g, b, _ := pixels.At(x, y).RGBA()
			rgb := [3]float64{linearColor(r), linearColor(g), linearColor(b)}
			for j := range ny {
				for i := range nx {
					weight := basis[i][x] * basis[j][y]
					for c, value := range rgb {
						factors[j*nx+i][c] += weight * value
					}
				}
			}
		}
	}
	const acScale = 2.0 / (side * side)
	var peak float64
	for _, factor := range factors[1:] {
		for _, value := range factor {
			peak = max(peak, math.Abs(value)*acScale)
		}
	}
	level := min(82, max(0, int(math.Round(peak*166))-1))
	var result [4 + 2*nx*ny]byte
	result[0] = blurAlphabet[(ny-1)*9+nx-1]
	result[1] = blurAlphabet[level]
	dc := 0
	for _, value := range factors[0] {
		dc = dc*256 + srgbColor(value/(side*side))
	}
	for i := 5; i >= 2; i-- {
		result[i] = blurAlphabet[dc%83]
		dc /= 83
	}
	for i, factor := range factors[1:] {
		ac := 0
		for _, value := range factor {
			v := value * acScale * 166 / float64(level+1)
			q := int(math.Floor(9.5 + math.Copysign(9*math.Sqrt(math.Abs(v)), v)))
			ac = ac*19 + min(18, max(0, q))
		}
		result[6+i*2], result[7+i*2] = blurAlphabet[ac/83], blurAlphabet[ac%83]
	}
	return string(result[:])
}

func linearColor(channel uint32) float64 {
	v := float64(channel) / 65535
	if v <= 0.04045 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

func srgbColor(v float64) int {
	if v <= 0.0031308 {
		return int(math.Round(v * 12.92 * 255))
	}
	return int(math.Round((1.055*math.Pow(v, 1/2.4) - 0.055) * 255))
}
