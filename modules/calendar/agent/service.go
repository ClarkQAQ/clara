package reminder

import (
	_ "embed"
	"strings"
	"text/template"

	"clara/internal/selected/calendar/cloud"
	"clara/internal/selected/calendar/cloud/service"
	"clara/internal/selected/chat/cloud/extension"
	store "clara/internal/store/cloud"
)

//go:embed calendar.md
var instructions string

var templates = template.Must(template.New("calendar").Option("missingkey=error").Parse(instructions))

func render(name string, data any) string {
	var text strings.Builder
	if err := templates.ExecuteTemplate(&text, name, data); err != nil {
		panic(err)
	}
	return strings.TrimSpace(text.String())
}

type Service struct{ Calendar calendar.API }

func New(db *store.Store) extension.Group {
	s := &Service{Calendar: service.Open(db)}
	if s.Calendar == nil {
		return extension.Group{}
	}
	return extension.Group{
		Read: s.Read, Write: s.Write, Writes: Writes, RecoverScript: s.RecoverScript, RecoverEffects: s.RecoverEffects,
		Policy: func(has map[string]bool, plan bool) (string, string, error) {
			if !has[List] {
				return "", "", nil
			}
			return "reminder_instructions", render("calendar-policy", !plan && has[Make]), nil
		},
	}
}
