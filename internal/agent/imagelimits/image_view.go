package imagelimits

import "fmt"

func (limits Limits) Description() string {
	return fmt.Sprintf(" The model's image limit is %d per request. Each image is scaled as needed to fit %d total pixels and a %d-pixel long side.", limits.InputImages, limits.ImageOutputPixels, limits.ImageEdge)
}
