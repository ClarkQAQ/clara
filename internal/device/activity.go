package device

import (
	"context"
	"maps"
	"slices"
	"sync"

	"clara/pkg/tool/fs/workspace"
)

type ActiveConversation struct {
	ID          string
	Directories []string
}

type activityRegistry struct {
	mu   sync.Mutex
	runs map[activityID]*runActivity
}

type activityID struct{ account, conversation, turn string }
type activityTarget struct{ kind, id string }
type runActivity struct {
	activityID
	registry *activityRegistry
	notify   func()
	done     <-chan struct{}
	targets  map[activityTarget]map[string]struct{}
}

type activityKey struct{}
type workspaceKey struct{}
type desktopWorkdirKey struct{}

// TrackActivity keeps device use across model steps, but not across a suspended
// execution. Late results from the previous execution cannot reattach its paths.
func (s *Service) TrackActivity(ctx context.Context, account, conversation, turn string) (context.Context, func()) {
	if s == nil {
		return ctx, func() {}
	}
	id := activityID{account, conversation, turn}
	r := &s.activity
	run := &runActivity{activityID: id, registry: r, done: ctx.Done(), targets: make(map[activityTarget]map[string]struct{})}
	run.notify = func() {
		if s.DB != nil {
			s.DB.NotifyPage(account, "devices")
		}
	}
	r.mu.Lock()
	if r.runs == nil {
		r.runs = make(map[activityID]*runActivity)
	}
	r.runs[id] = run
	r.mu.Unlock()
	return context.WithValue(ctx, activityKey{}, run), func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.runs[id] == run {
			delete(r.runs, id)
			if len(run.targets) > 0 {
				run.notify()
			}
		}
	}
}

// WithToolWorkspace is applied after prompt preparation. A child task supplies
// its own workspace while retaining the parent conversation's execution.
func WithToolWorkspace(ctx context.Context, cwd string) context.Context {
	if ctx.Value(activityKey{}) == nil {
		return ctx
	}
	target, _ := (workspace.Resolver{}).Resolve(cwd, "")
	switch target.Scheme {
	case "device":
		target.Scheme = "desktop"
	case "sftp":
		target.Scheme = "ssh"
	}
	return context.WithValue(ctx, workspaceKey{}, target)
}

func withoutToolWorkspace(ctx context.Context) context.Context {
	return context.WithValue(ctx, workspaceKey{}, nil)
}

func recordActivity(ctx context.Context, account, kind, id, directory string) {
	run, _ := ctx.Value(activityKey{}).(*runActivity)
	cwd, ok := ctx.Value(workspaceKey{}).(workspace.Target)
	if !ok || run == nil || run.account != account {
		return
	}
	r := run.registry
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.runs[run.activityID] != run {
		return
	}
	target := activityTarget{kind, id}
	dirs := run.targets[target]
	first, before := dirs == nil, len(dirs)
	if dirs == nil {
		dirs = make(map[string]struct{})
		run.targets[target] = dirs
	}
	if directory != "" {
		dirs[directory] = struct{}{}
	}
	if cwd.Scheme == kind && cwd.Alias == id {
		dirs[cwd.Path] = struct{}{}
	}
	if first || len(dirs) != before {
		run.notify()
	}
}

func (s *Service) ActiveConversations(account, kind, id string) []ActiveConversation {
	if s == nil {
		return nil
	}
	byChat := make(map[string][]string)
	r := &s.activity
	r.mu.Lock()
	for key, run := range r.runs {
		if key.account != account {
			continue
		}
		select {
		case <-run.done:
			delete(r.runs, key)
			continue
		default:
		}
		if dirs := run.targets[activityTarget{kind, id}]; dirs != nil {
			byChat[key.conversation] = slices.AppendSeq(byChat[key.conversation], maps.Keys(dirs))
		}
	}
	r.mu.Unlock()
	var active []ActiveConversation
	for _, chat := range slices.Sorted(maps.Keys(byChat)) {
		dirs := byChat[chat]
		slices.Sort(dirs)
		active = append(active, ActiveConversation{ID: chat, Directories: slices.Compact(dirs)})
	}
	return active
}
