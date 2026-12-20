package agent

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"clara/internal/db/ent"
	"clara/internal/db/ent/agenttickobservation"
	"clara/internal/db/ent/agenttickrun"
	"clara/internal/db/ent/agentticksubscription"
	"clara/internal/db/ent/predicate"
	"clara/internal/db/ent/residentagent"
	"clara/internal/db/entstore"
	"clara/internal/id"
	"clara/internal/toolchannel"
)

const (
	TickRunPageSize   = 30
	tickRunPruneBatch = 500
)

type TickStatus struct {
	Interval                  time.Duration
	NextAt, NextBefore        int64
	Disabled, Paused, Running bool
	Runs                      []TickRun
}

type TickRun struct {
	ID, State, Trigger, Reason, MessageID                      string
	Cursor, ScheduledAt, StartedAt, FinishedAt                 int64
	Checked                                                    int
	Findings                                                   []TickFinding
	OrganizationState, OrganizationSummary, OrganizationReason string
	WebReason                                                  string
}

type TickSubscription struct {
	ID            string `json:"id"`
	Target        string `json:"target"`
	UpdatedAt     int64  `json:"updated_at"`
	LastCheckedAt int64  `json:"last_checked_at"`
}

// TickFinding is the saved result of the previous web research worker.
type TickFinding struct {
	Key         string `json:"key"`
	Title       string `json:"title"`
	Summary     string `json:"summary"`
	URL         string `json:"url"`
	Fingerprint string `json:"fingerprint"`
}

func (s *Service) ListAgentTicks(ctx context.Context, account string, before int64) (TickStatus, error) {
	return s.ListFilteredAgentTicks(ctx, account, before, "", false)
}

func (s *Service) ListFilteredAgentTicks(ctx context.Context, account string, before int64, status string, hideScheduled bool) (TickStatus, error) {
	settings := s.Limits()
	result := TickStatus{Interval: settings.TickInterval, Disabled: !settings.TickEnabled}
	if before < 0 {
		return result, ErrInvalid
	}
	filters := []predicate.AgentTickRun{agenttickrun.Not(expiredTickRun(now() - s.Blobs.Limits().TickRetention.Milliseconds()))}
	switch status {
	case "":
	case "running":
		filters = append(filters, agenttickrun.StateEQ(agenttickrun.StateRunning))
	case "needs_attention":
		filters = append(filters, agenttickrun.StateIn(agenttickrun.StateFailed, agenttickrun.StateInterrupted))
	case "completed":
		filters = append(filters, agenttickrun.StateIn(agenttickrun.StateCommitted, agenttickrun.StateDiscarded))
	default:
		return result, ErrInvalid
	}
	if hideScheduled {
		filters = append(filters, agenttickrun.TriggerNEQ(agenttickrun.TriggerScheduled))
	}
	if before > 0 {
		filters = append(filters, agenttickrun.IDLT(before))
	}
	err := s.DB.Read(ctx, func(tx *ent.Tx) error {
		agent, err := tx.ResidentAgent.Query().Where(residentagent.AccountIDEQ(account)).Only(ctx)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		result.NextAt, result.Paused = agent.TickNextAt, agent.Paused
		result.Running, err = agent.QueryTickRuns().Where(agenttickrun.StateEQ(agenttickrun.StateRunning)).Exist(ctx)
		if err != nil {
			return err
		}
		if result.Disabled || result.Running {
			result.NextAt = 0
		}
		query := agent.QueryTickRuns().Where(filters...)
		rows, err := query.Order(ent.Desc(agenttickrun.FieldID)).Limit(TickRunPageSize + 1).All(ctx)
		if err != nil {
			return err
		}
		if len(rows) > TickRunPageSize {
			rows = rows[:TickRunPageSize]
			result.NextBefore = rows[len(rows)-1].ID
		}
		for _, row := range rows {
			value := TickRun{
				ID: row.Key, State: string(row.State), Trigger: string(row.Trigger), Reason: row.Reason,
				MessageID: row.MessageID, Cursor: row.ID, ScheduledAt: row.ScheduledAt, StartedAt: row.StartedAt,
				FinishedAt: row.FinishedAt, Checked: row.Checked,
				OrganizationState: row.OrganizationState, OrganizationSummary: row.OrganizationSummary,
				OrganizationReason: row.OrganizationReason, WebReason: row.WebReason,
			}
			if len(row.Findings) != 0 {
				if err := json.Unmarshal(row.Findings, &value.Findings); err != nil {
					return err
				}
			}
			result.Runs = append(result.Runs, value)
		}
		return nil
	})
	return result, err
}

func expiredTickRun(cutoff int64) predicate.AgentTickRun {
	return agenttickrun.And(agenttickrun.StateNEQ(agenttickrun.StateRunning), agenttickrun.Or(
		agenttickrun.And(agenttickrun.StartedAtGT(0), agenttickrun.StartedAtLT(cutoff)),
		agenttickrun.And(agenttickrun.StartedAtLTE(0), agenttickrun.ScheduledAtLT(cutoff)),
	))
}

func (s *Service) PruneAgentTickRuns(ctx context.Context, at time.Time) error {
	expired := expiredTickRun(at.Add(-s.Blobs.Limits().TickRetention).UnixMilli())
	for {
		var count int
		err := s.DB.Write(ctx, func(tx *ent.Tx) error {
			ids, err := tx.AgentTickRun.Query().Where(expired).Limit(tickRunPruneBatch).IDs(ctx)
			count = len(ids)
			if err != nil || count == 0 {
				return err
			}
			_, err = tx.AgentTickRun.Delete().Where(expired, agenttickrun.IDIn(ids...)).Exec(ctx)
			return err
		})
		if err != nil || count < tickRunPruneBatch {
			return err
		}
	}
}

func tickSubscriptionValue(row *ent.AgentTickSubscription) TickSubscription {
	return TickSubscription{ID: row.ID, Target: row.Target, UpdatedAt: row.UpdatedAt, LastCheckedAt: row.LastCheckedAt}
}

func (s *Service) ListTickSubscriptions(ctx context.Context, account string) ([]TickSubscription, error) {
	rows, err := s.DB.AgentTickSubscription.Query().
		Where(agentticksubscription.HasAgentWith(residentagent.AccountIDEQ(account))).
		Order(ent.Desc(agentticksubscription.FieldUpdatedAt, agentticksubscription.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}
	values := make([]TickSubscription, 0, len(rows))
	for _, row := range rows {
		values = append(values, tickSubscriptionValue(row))
	}
	return values, nil
}

func (s *Service) tickSubscriptionTarget(ctx context.Context, account, target string) (string, error) {
	target = strings.TrimSpace(target)
	lower := strings.ToLower(target)
	if strings.HasPrefix(lower, "http:") || strings.HasPrefix(lower, "https:") {
		canonical := tickCanonicalURL(target)
		if canonical == "" {
			return "", ErrInvalid
		}
		return canonical, nil
	}
	if target == "" {
		return "", ErrInvalid
	}
	channels, err := s.ToolChannels.Available(ctx, account)
	if err != nil {
		return "", err
	}
	if search, ok := channels[toolchannel.Search]; ok && utf8.RuneCountInString(target) > search.Limits.Effective().WebQueryRunes {
		return "", ErrInvalid
	}
	return target, nil
}

func tickCanonicalURL(raw string) string {
	if len(raw) > 8192 {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.User != nil || parsed.Hostname() == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return ""
	}
	parsed.Host = strings.ToLower(parsed.Host)
	parsed.Fragment, parsed.RawFragment = "", ""
	if parsed.Path == "" {
		parsed.Path = "/"
	}
	return parsed.String()
}

func (s *Service) PutTickSubscription(ctx context.Context, account string, value TickSubscription) (TickSubscription, error) {
	target, err := s.tickSubscriptionTarget(ctx, account, value.Target)
	if err != nil {
		return TickSubscription{}, err
	}
	if value.ID == "" {
		if _, err := s.Clara.Ensure(ctx, account); err != nil {
			return TickSubscription{}, err
		}
	}
	var saved TickSubscription
	var scheduled bool
	err = s.DB.Write(ctx, func(tx *ent.Tx) error {
		owner, err := s.DB.LockAccount(ctx, tx, account)
		if err != nil {
			return err
		}
		if owner.Disabled {
			return &ent.NotFoundError{}
		}
		if err := RequirePersonalAgent(ctx, tx.Client(), account); err != nil {
			return err
		}
		agent, err := tx.ResidentAgent.Query().Where(residentagent.AccountIDEQ(account)).Only(ctx)
		if err != nil {
			return err
		}
		if value.ID == "" {
			existing, err := agent.QueryTickSubscriptions().Where(agentticksubscription.TargetEQ(target)).First(ctx)
			if err == nil {
				saved = tickSubscriptionValue(existing)
				return nil
			}
			if !ent.IsNotFound(err) {
				return err
			}
		}
		at := now()
		var row *ent.AgentTickSubscription
		if value.ID == "" {
			row, err = tx.AgentTickSubscription.Create().SetID(id.New("tick_subscription")).
				SetAgentID(agent.ID).SetTarget(target).SetUpdatedAt(at).Save(ctx)
		} else {
			row, err = agent.QueryTickSubscriptions().Where(agentticksubscription.IDEQ(value.ID)).Only(ctx)
			if err != nil {
				return err
			}
			if row.Target == target {
				saved = tickSubscriptionValue(row)
				return nil
			}
			var duplicate bool
			duplicate, err = agent.QueryTickSubscriptions().Where(agentticksubscription.TargetEQ(target)).Exist(ctx)
			if err != nil {
				return err
			}
			if duplicate {
				return ErrInvalid
			}
			row, err = tx.AgentTickSubscription.UpdateOneID(row.ID).SetTarget(target).AddRevision(1).
				SetUpdatedAt(at).SetLastCheckedAt(0).SetRequested(true).Save(ctx)
			if err == nil {
				err = deleteTickObservation(ctx, tx, agent.ID, tickSubscriptionClueKey(row.ID))
			}
		}
		if err != nil {
			return err
		}
		saved = tickSubscriptionValue(row)
		scheduled = true
		entstore.MarkChangeAfterCommit(ctx, tx)
		return tx.ResidentAgent.UpdateOneID(agent.ID).SetTickScheduleBase(at).SetTickNextAt(at).Exec(ctx)
	})
	if err == nil && scheduled {
		s.signalAgentTick()
	}
	return saved, err
}

func (s *Service) DeleteTickSubscription(ctx context.Context, account, subscriptionID string) error {
	if subscriptionID == "" {
		return ErrInvalid
	}
	return s.DB.Write(ctx, func(tx *ent.Tx) error {
		if _, err := s.DB.LockAccount(ctx, tx, account); err != nil {
			return err
		}
		row, err := tx.AgentTickSubscription.Query().Where(agentticksubscription.IDEQ(subscriptionID),
			agentticksubscription.HasAgentWith(residentagent.AccountIDEQ(account))).Only(ctx)
		if err != nil {
			return err
		}
		if err := tx.AgentTickSubscription.DeleteOneID(row.ID).Exec(ctx); err != nil {
			return err
		}
		entstore.MarkChangeAfterCommit(ctx, tx)
		return deleteTickObservation(ctx, tx, row.AgentID, tickSubscriptionClueKey(row.ID))
	})
}

func tickSubscriptionClueKey(subscriptionID string) string { return "subscription:" + subscriptionID }

func deleteTickObservation(ctx context.Context, tx *ent.Tx, agentID int64, key string) error {
	_, err := tx.AgentTickObservation.Delete().Where(agenttickobservation.AgentIDEQ(agentID),
		agenttickobservation.ClueKeyEQ(key)).Exec(ctx)
	return err
}

func readTickFindings(raw json.RawMessage) ([]TickFinding, error) {
	var findings []TickFinding
	if len(raw) == 0 {
		return findings, nil
	}
	err := json.Unmarshal(raw, &findings)
	return findings, err
}

func (s *Service) agentTickFindings(ctx context.Context, account string) ([]TickFinding, error) {
	row, err := s.DB.ResidentAgent.Query().Where(residentagent.AccountIDEQ(account)).
		Select(residentagent.FieldTickFindings).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return readTickFindings(row.TickFindings)
}

func boundedTickFindings(findings []TickFinding) []TickFinding {
	return findings[:min(len(findings), 8)]
}
