package terminal

import (
	"fmt"
	"slices"
	"strings"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/tui"
)

type imageSpan struct {
	start, end int
	attachment session.Attachment
	pending    bool
	original   string
}

func imageLabel(index int) string { return fmt.Sprintf("[Image #%d]", index+1) }

func (e *editor) insertImage(item session.Attachment) {
	start := e.at
	label := imageLabel(len(e.images))
	e.insert(label)
	if e.at-start != len(label) {
		return
	}
	e.images = append(e.images, imageSpan{start: start, end: e.at, attachment: item})
}

func (e *editor) insertPending(original string) {
	text := original
	if text == "" {
		text = "[Loading image…]"
	}
	start := e.at
	e.insert(text)
	if e.at-start == len(tui.Clean(text)) {
		e.images = append(e.images, imageSpan{start: start, end: e.at, pending: true, original: original})
	}
}

func (e *editor) imageAttachments() []session.Attachment {
	slices.SortFunc(e.images, func(a, b imageSpan) int { return a.start - b.start })
	var items []session.Attachment
	for i := range e.images {
		span := &e.images[i]
		if span.pending {
			continue
		}
		label := imageLabel(len(items))
		oldEnd := span.end
		delta := len(label) - (oldEnd - span.start)
		e.text = e.text[:span.start] + label + e.text[oldEnd:]
		span.end += delta
		e.shiftSkills(oldEnd, delta)
		if e.at >= oldEnd {
			e.at += delta
		}
		for j := i + 1; j < len(e.images); j++ {
			e.images[j].start += delta
			e.images[j].end += delta
		}
		items = append(items, span.attachment)
	}
	return items
}

func (a *app) syncDraftImages() { a.attachments = a.editor.imageAttachments() }

func (a *app) setDraft(text string, items []session.Attachment) {
	a.editor.restoreImages(text, items)
	if a.conv != nil {
		if _, err := a.refreshSkillCatalog(); err == nil {
			a.editor.restoreSkills(a.view.skillNames)
		}
	}
	a.syncDraftImages()
}

func (e *editor) restoreImages(text string, items []session.Attachment) {
	e.replace(text)
	e.images = imageMarkers(e.text, len(items))
	for i := range e.images {
		e.images[i].attachment = items[i]
	}
	for _, item := range items[len(e.images):] {
		e.insertImage(item)
	}
}

func imageMarkers(text string, count int) []imageSpan {
	var images []imageSpan
	offset := 0
	for i := range count {
		label := imageLabel(i)
		at := strings.Index(text[offset:], label)
		if at < 0 {
			break
		}
		start := offset + at
		offset = start + len(label)
		images = append(images, imageSpan{start: start, end: offset})
	}
	return images
}

func (e *editor) appendDraft(other editor) {
	separator := ""
	if e.text != "" && other.text != "" {
		separator = "\n"
	}
	offset := len(e.text) + len(separator)
	e.text += separator + other.text
	for _, span := range other.images {
		span.start += offset
		span.end += offset
		e.images = append(e.images, span)
	}
	for _, span := range other.skills {
		span.Start += offset
		span.End += offset
		e.skills = append(e.skills, span)
	}
	e.at = len(e.text)
	e.imageAttachments()
}
