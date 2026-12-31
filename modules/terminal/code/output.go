package terminal

import (
	"context"
	"encoding/base64"
	"fmt"
	"slices"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/tui"
)

func (a *app) chooseOutput() {
	p := &picker{kind: "outputs", title: "Command output and script results"}
	add := func(turn session.Turn) {
		for _, cell := range slices.Backward(turn.Cells) {
			t := cell.Tool
			if t != nil && (t.Shell() || t.Name == "codemode" && t.OutputKnown) {
				p.items = append(p.items, choice{id: t.Key(), label: outputLabel(*t)})
				p.outputs = append(p.outputs, *t)
			}
		}
	}
	if turn := a.conv.Store.ActiveTurn(); turn != nil {
		add(*turn)
	}
	for i := a.conv.Store.TurnCount() - 1; i >= 0; i-- {
		turn, err := a.conv.Store.ReadTurn(i)
		if err != nil {
			a.notice(err)
			return
		}
		add(turn)
	}
	if len(p.items) == 0 {
		a.hint = "No output"
		return
	}
	a.picker = p
}

func outputLabel(t session.ToolActivity) string {
	if t.Name == "codemode" {
		return t.Status + " · Script · " + tui.SingleLine(t.Code())
	}
	return t.Status + " · " + t.Detail
}

func (a *app) openOutput(p *picker) {
	t := p.outputs[p.selected]
	a.picker = &picker{kind: "output", previous: p, followOutput: t.Active()}
	a.showOutput(t)
}

func (a *app) refreshOutput(t session.ToolActivity) {
	p := a.picker
	if p == nil {
		return
	}
	if p.kind == "output" {
		p = p.previous
	}
	if p == nil || p.kind != "outputs" {
		return
	}
	for i, item := range p.items {
		if item.id == t.Key() {
			p.items[i].label = outputLabel(t)
			p.outputs[i] = t
			if a.picker.kind == "output" && p.selected == i {
				a.showOutput(t)
			}
			return
		}
	}
}

func (a *app) showOutput(t session.ToolActivity) {
	p := a.picker
	var err error
	missing := t.OutputBytes - int64(len(p.preview))
	if t.Active() && missing >= 0 && missing <= int64(len(t.Output)) {
		p.preview += t.Output[int64(len(t.Output))-missing:]
	} else {
		p.preview, err = session.CommandOutput(context.Background(), a.host.Config.Home, t)
	}
	label := outputLabel(t)
	if err != nil {
		p.preview = t.Output
		label = "Full output unavailable · " + label
	} else if t.OutputIncomplete {
		label = "Incomplete · " + label
	}
	p.title = fmt.Sprintf("%d bytes · %s", len(p.preview), label)
}

func (a *app) copyOutput(text string) {
	// OSC 52 requests a clipboard write from the terminal, including over SSH.
	_, err := fmt.Fprintf(a.view.Output, "\x1b]52;c;%s\x07", base64.StdEncoding.EncodeToString([]byte(text)))
	if err != nil {
		a.notice(err)
	}
}
