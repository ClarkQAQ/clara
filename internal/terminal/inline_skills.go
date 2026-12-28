package terminal

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"clara/internal/coding"
)

type inlineSpan struct {
	start, end int
}

func (e editor) inlineSpans() []inlineSpan {
	spans := slices.Clone(e.skills)
	for _, image := range e.images {
		spans = append(spans, inlineSpan{start: image.start, end: image.end})
	}
	slices.SortFunc(spans, func(a, b inlineSpan) int { return a.start - b.start })
	return spans
}

func (e *editor) insertSkill(name string) {
	start := e.at
	text := "$" + name
	e.insert(text)
	if e.at-start == len(text) {
		e.skills = append(e.skills, inlineSpan{start: start, end: e.at})
	}
}

func (e *editor) shiftSkills(from, delta int) {
	for i := range e.skills {
		if e.skills[i].start >= from {
			e.skills[i].start += delta
			e.skills[i].end += delta
		}
	}
}

func (a *app) refreshSkillCatalog() ([]coding.Skill, error) {
	skills, err := a.conv.ManageSkills(a.ctx)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(skills))
	for i, skill := range skills {
		names[i] = "$" + skill.Name
	}
	slices.SortFunc(names, func(a, b string) int { return len(b) - len(a) })
	a.view.skillNames = names
	return skills, nil
}

func (e *editor) restoreSkills(names []string) {
	e.skills = nil
	if len(names) == 0 {
		return
	}
	images := e.images
	for at := 0; at < len(e.text); {
		offset := strings.IndexByte(e.text[at:], '$')
		if offset < 0 {
			break
		}
		start := at + offset
		at = start + 1
		for len(images) > 0 && images[0].end < start {
			images = images[1:]
		}
		previous, _ := utf8.DecodeLastRuneInString(e.text[:start])
		afterImage := len(images) > 0 && images[0].end == start
		if start > 0 && !afterImage && !unicode.IsSpace(previous) {
			continue
		}
		for _, name := range names {
			if !strings.HasPrefix(e.text[start:], name) {
				continue
			}
			end := start + len(name)
			next, _ := utf8.DecodeRuneInString(e.text[end:])
			if skillNameRune(next) {
				continue
			}
			e.skills = append(e.skills, inlineSpan{start: start, end: end})
			at = end
			break
		}
	}
}
