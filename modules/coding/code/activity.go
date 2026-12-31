package coding

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	session "clara/internal/selected/coding/code/store"
	"clara/pkg/core"
	"clara/pkg/model"
	"clara/pkg/tool/question"
)

type activityLog struct {
	store      *session.Store
	mu         sync.Mutex
	calls      map[string]session.ToolActivity
	publish    func(session.ToolActivity) error
	currentRun func() string
}

func newActivityLog(currentRun func() string, publish func(session.ToolActivity) error) *activityLog {
	return &activityLog{calls: map[string]session.ToolActivity{}, publish: publish, currentRun: currentRun}
}

func (l *activityLog) start(call model.ToolCallContent) error {
	if question.IsTool(call.ToolName) {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	activity := session.NewToolActivity(call, time.Now())
	activity.ID = l.currentRun() + ":" + call.ToolCallID
	l.store.SaveToolArguments(&activity, call.Input)
	if call.ParentToolCallID != "" {
		parentID := l.currentRun() + ":" + call.ParentToolCallID
		if parent, ok := l.calls[parentID]; ok {
			parent.CallCount++
			l.calls[parentID] = parent
			if err := l.publish(parent); err != nil {
				return err
			}
		}
	}
	l.calls[activity.ID] = activity
	return l.publish(activity)
}

func (l *activityLog) output(callID string, offset int64, text string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	key := l.currentRun() + ":" + callID
	activity, ok := l.calls[key]
	if !ok {
		return nil
	}
	if err := l.store.AppendCommandOutput(key, offset, text); err != nil {
		return err
	}
	activity.AppendOutput(offset, text)
	l.calls[key] = activity
	return l.publish(activity)
}

func (l *activityLog) complete(result model.ToolResultContent) error {
	if question.IsTool(result.ToolName) {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	key := l.currentRun() + ":" + result.ToolCallID
	activity, ok := l.calls[key]
	if !ok {
		activity = session.NewToolActivity(model.ToolCallContent{ToolCallID: result.ToolCallID, ToolName: result.ToolName}, time.Now())
		activity.ID = key
	}
	activity = activity.WithResult(result, time.Now())
	if activity.Name == "codemode" && l.store != nil {
		l.saveScriptOutput(&activity, result)
	} else if !activity.OutputKnown {
		l.store.SaveToolResult(&activity, result)
	}
	if err := l.publish(activity); err != nil {
		return err
	}
	if activity.Shell() && activity.OutputRef != "" && l.store != nil {
		l.store.FinishCommandOutput(key)
	}
	delete(l.calls, key)
	return nil
}

func (l *activityLog) saveScriptOutput(activity *session.ToolActivity, result model.ToolResultContent) {
	meta := core.ScriptDetails(result.ClientMetadata)
	activity.OutputKnown, activity.OutputIncomplete = true, meta.OutputIncomplete
	activity.OutputRef, activity.OutputBytes = meta.OutputRef, meta.OutputBytes
	var body string
	var err error
	if meta.OutputRef != "" {
		body, err = l.store.Get(context.Background(), meta.OutputRef)
	} else if !meta.OutputIncomplete {
		body = scriptText(result)
		activity.OutputBytes = int64(len(body))
		activity.OutputRef, err = l.store.Put(context.Background(), body)
	}
	if err != nil {
		activity.OutputIncomplete, activity.OutputSaveError = true, err.Error()
	} else if !activity.OutputIncomplete {
		activity.Output, activity.Omitted = session.PreviewOutput(body, 16<<10)
	}
}

func scriptText(result model.ToolResultContent) string {
	if text, ok := model.AsToolResultOutputType[model.ToolResultOutputContentText](result.Result); ok {
		return text.Text
	}
	if media, ok := model.AsToolResultOutputType[model.ToolResultOutputContentMedia](result.Result); ok {
		return media.Text
	}
	if failure, ok := model.AsToolResultOutputType[model.ToolResultOutputContentError](result.Result); ok && failure.Error != nil {
		return failure.Error.Error()
	}
	return ""
}

func (l *activityLog) finish(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for key, activity := range l.calls {
		if !activity.Active() || (activity.Owner != "" && activity.Owner != "main") || !strings.HasPrefix(key, l.currentRun()+":") {
			continue
		}
		activity.Finished = time.Now()
		activity.DurationMS = max(0, activity.Finished.Sub(activity.Started).Milliseconds())
		activity.Status = "failed"
		activity.Error = "Execution ended before a result was recorded"
		activity.OutputIncomplete = activity.Shell()
		if errors.Is(err, context.Canceled) {
			activity.Status = "cancelled"
			activity.Error = "Interrupted"
		}
		if errors.Is(err, context.DeadlineExceeded) {
			activity.Error = "Timed out before a result was recorded"
		}
		_ = l.publish(activity)
		delete(l.calls, key)
	}
}
