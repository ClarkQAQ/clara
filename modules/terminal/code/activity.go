package terminal

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/tui"
)

type activityState struct {
	started    time.Time
	thinking   bool
	lastText   time.Time
	header     string
	retry      *session.RetryStatus
	retryUntil time.Time
	failure    *session.Failure
}

var workingVerbs = []string{"Proofing", "Considering", "Pondering", "Brewing", "Exploring", "Composing", "Crafting", "Checking", "Cogitating"}

func (s *activityState) start() {
	s.started = time.Now()
	s.startStep()
}

func (s *activityState) startStep() {
	*s = activityState{started: s.started, header: workingVerbs[rand.IntN(len(workingVerbs))]}
}

func elapsedCompact(duration time.Duration) string {
	seconds := max(0, int64(duration/time.Second))
	if seconds < 60 {
		return fmt.Sprintf("%ds", seconds)
	}
	if seconds < 3600 {
		return fmt.Sprintf("%dm %02ds", seconds/60, seconds%60)
	}
	return fmt.Sprintf("%dh %02dm %02ds", seconds/3600, seconds/60%60, seconds%60)
}

func summaryTitle(text string) string {
	text = tui.Clean(text)
	if at := strings.Index(text, "**"); at >= 0 {
		if end := strings.Index(text[at+2:], "**"); end >= 0 {
			return tui.Truncate(tui.SingleLine(text[at+2:at+2+end]), 100)
		}
	}
	first, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	return tui.Truncate(strings.Trim(first, " #*"), 100)
}

func (a *app) interruptHint() string {
	if hint := a.hints("Esc"); hint != "" {
		return " (" + strings.ToLower(hint) + " to interrupt)"
	}
	return ""
}

func (a *app) activityRows(now time.Time) []string {
	p := &a.view
	if a.run == nil && a.op == nil {
		return nil
	}
	header := a.activity.header
	if a.activity.thinking {
		header = "Thinking"
	} else if header == "" {
		header = "Working"
	}
	detail := ""
	style := tui.Dim
	if a.op != nil {
		header = a.opLabel
	} else if a.activity.failure != nil {
		header = "Error · " + a.activity.failure.Kind
		detail = a.activity.failure.Message
		style = "\x1b[31m"
	} else if retry := a.activity.retry; retry != nil {
		header = fmt.Sprintf("Reconnecting… %d/%d", retry.Attempt, retry.Limit)
		detail = retry.Kind + " · " + retry.Message
		if wait := a.activity.retryUntil.Sub(now); wait > 0 {
			detail += " · retry in " + elapsedCompact(wait+time.Second)
		}
	} else {
		for _, tool := range a.toolGroup {
			if tool.Active() {
				header = "Running " + toolTitle(tool)
				if tool.Interaction != "" {
					header = tool.Title
				}
				break
			}
		}
		for _, cell := range a.view.history {
			if cell.Tool != nil && cell.Tool.Active() {
				header = "Running " + toolTitle(*cell.Tool)
			}
		}
	}
	label := tui.SingleLine(header) + a.interruptHint()
	prefix := p.indicator(now) + " "
	if p.Width < 4 {
		prefix = ""
	}
	rows := []string{p.Style(style, prefix+tui.Truncate(label, max(1, p.Width-tui.Width(prefix))))}
	if detail != "" {
		for i, row := range tui.Wrap(tui.Clean(detail), max(1, p.Width-4)) {
			prefix := "    "
			if i == 0 {
				prefix = "  └ "
			}
			if p.Width < 6 {
				prefix = ""
			}
			rows = append(rows, p.Style(tui.Dim, prefix+tui.Truncate(row.Text, max(1, p.Width-tui.Width(prefix)))))
			if i == 1 {
				break
			}
		}
	}
	if summary := a.backgroundSummary(); summary != "" {
		combined := label + " · " + summary
		if tui.Width(prefix+combined) <= p.Width {
			rows[0] = p.Style(style, prefix+combined)
		} else {
			rows = append(rows, p.Style(tui.Dim, tui.Truncate("  "+summary, p.Width)))
		}
	}
	return append(rows, "")
}

func (a *app) runError(err error) {
	failure := session.DescribeFailure(err)
	if a.activity.failure != nil {
		failure = *a.activity.failure
	}
	failure.Message = a.host.Config.Redact(failure.Message)
	a.view.message("error", failure.Kind+" · "+failure.Message)
}
