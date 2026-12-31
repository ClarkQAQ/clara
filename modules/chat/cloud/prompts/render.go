package prompts

import (
	"embed"
	"fmt"
	"strings"
	"text/template"
)

//go:embed *.md
var assets embed.FS

var templates = template.Must(template.New("prompts").Option("missingkey=error").ParseFS(assets, "*.md"))

func Render(name string, data any) (string, error) {
	var output strings.Builder
	if err := templates.ExecuteTemplate(&output, name, data); err != nil {
		return "", fmt.Errorf("render prompt %q: %w", name, err)
	}
	return strings.TrimSpace(output.String()), nil
}

// MustRender is for fixed templates and data evaluated at package initialization.
func MustRender(name string, data any) string {
	value, err := Render(name, data)
	if err != nil {
		panic(err)
	}
	return value
}
