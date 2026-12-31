package device

import (
	"context"
	"fmt"
	"log/slog"
	"runtime"
	"slices"
	"sync"
	"time"

	"clara/ent/cloud/account"
	"clara/ent/cloud/device"
	"clara/ent/cloud/session"
	store "clara/internal/store/cloud"
)

const statusInterval = time.Minute

type statusMonitor struct {
	once    sync.Once
	changed chan struct{}
}

func (m *statusMonitor) wake() {
	m.once.Do(func() { m.changed = make(chan struct{}, 1) })
	select {
	case m.changed <- struct{}{}:
	default:
	}
}

type statusTarget struct{ owner, kind, id string }

type statusSource struct {
	link         *desktopLink
	generation   uint64
	ssh          context.Context
	id, revision int64
}

func (s *Service) statusTargets(ctx context.Context) (map[statusTarget]statusSource, error) {
	targets := make(map[statusTarget]statusSource)
	if access := s.sshContext(); access != nil {
		rows, err := s.DB.Device.Query().Where(device.EnabledEQ(true), device.KeyIDNEQ(""),
			device.HasAccountWith(account.DisabledEQ(false))).
			Select(device.FieldID, device.FieldAccountID, device.FieldAlias, device.FieldRevision).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			targets[statusTarget{row.AccountID, "ssh", row.Alias}] = statusSource{ssh: access, id: row.ID, revision: row.Revision}
		}
	}

	s.desktops.mu.Lock()
	logins := make([]string, 0, len(s.desktops.links))
	for _, link := range s.desktops.links {
		logins = append(logins, link.session)
	}
	s.desktops.mu.Unlock()
	// Bound query parameters, not the number of connected desktops.
	for batch := range slices.Chunk(logins, 200) {
		rows, err := s.DB.Session.Query().Where(session.IDIn(batch...), session.DesktopEQ(true),
			session.HasAccountWith(account.DisabledEQ(false))).
			Select(session.FieldID, session.FieldAccountID, session.FieldClientID).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			link := s.desktops.lookup(desktopKey{row.AccountID, row.ClientID})
			if link == nil || link.session != row.ID {
				continue
			}
			link.mu.Lock()
			if link.enabled {
				targets[statusTarget{row.AccountID, "desktop", row.ClientID}] = statusSource{link: link, generation: link.generation}
			}
			link.mu.Unlock()
		}
	}
	return targets, nil
}

func (s *Service) RunStatusMonitor(ctx context.Context, log *slog.Logger) {
	changes, stop := s.DB.WatchDeviceTargets()
	defer stop()
	s.monitor.run(store.WithoutDebugLogging(ctx), log, changes, s.statusTargets, s.CollectStatus)
}

func (m *statusMonitor) run(ctx context.Context, log *slog.Logger, changes <-chan struct{},
	discover func(context.Context) (map[statusTarget]statusSource, error),
	collect func(context.Context, string, string, string) (Status, error),
) {
	type job struct {
		source statusSource
		cancel context.CancelFunc
	}
	var workers sync.WaitGroup
	defer workers.Wait()
	active := make(map[statusTarget]job)
	stopped := make(chan statusTarget)
	// Pace simultaneous logins on startup without serializing behind one slow host.
	slots := make(chan struct{}, max(2, runtime.GOMAXPROCS(0)))
	start := func(target statusTarget, source statusSource) {
		task, cancel := context.WithCancel(ctx)
		active[target] = job{source, cancel}
		workers.Go(func() {
			defer func() {
				select {
				case stopped <- target:
				case <-ctx.Done():
				}
			}()
			for task.Err() == nil {
				select {
				case <-task.Done():
					return
				case slots <- struct{}{}:
				}
				if task.Err() == nil {
					_, err := collect(task, target.owner, target.kind, target.id)
					if err != nil && task.Err() == nil {
						log.WarnContext(task, "device status collection failed", "kind", target.kind, "error_type", fmt.Sprintf("%T", err))
					}
				}
				<-slots
				select {
				case <-task.Done():
					return
				case <-time.After(statusInterval):
				}
			}
		})
	}

	var retry <-chan time.Time
	m.wake()
	var targets map[statusTarget]statusSource
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case target := <-stopped:
			// Wait for cancellation to finish before sampling a replacement.
			delete(active, target)
			if source, ok := targets[target]; ok {
				start(target, source)
			}
			continue
		case <-changes:
		case <-retry:
		case <-m.changed:
		}
		retry = nil
		next, err := discover(ctx)
		if err != nil {
			retry = time.After(statusInterval)
			if ctx.Err() == nil {
				log.WarnContext(ctx, "device status discovery failed", "error_type", fmt.Sprintf("%T", err))
			}
			continue
		}
		targets = next
		for target, current := range active {
			if source, ok := targets[target]; !ok || source != current.source {
				current.cancel()
			}
		}
		for target, source := range targets {
			if _, ok := active[target]; !ok {
				start(target, source)
			}
		}
	}
}
