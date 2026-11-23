package server

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"os"
	"strings"
	"time"

	"clara-cloud/ent"
	"clara-cloud/ent/auditentry"
	"clara-cloud/internal/agent"
	"clara-cloud/internal/audit"
	"clara-cloud/internal/db/entstore"
	"clara-cloud/internal/requestlog"
	v1 "clara-cloud/internal/rpc/clara/v1"
	"connectrpc.com/connect"
)

func validRange(from, until int64) bool {
	return from >= 0 && (until == 0 || until > from)
}

func requestFilter(f *v1.LogFilter) requestlog.Filter {
	return requestlog.Filter{From: f.GetFrom(), Until: f.GetUntil(), Account: f.GetAccount(), Model: f.GetModel(), State: f.GetState()}
}

func auditFilter(f *v1.LogFilter, before int64) audit.Filter {
	return audit.Filter{From: f.GetFrom(), Until: f.GetUntil(), Actor: f.GetActor(), Action: f.GetAction(), Before: before}
}

func asRequest(e requestlog.Entry, labels map[string]string) *v1.RequestLog {
	msg := &v1.RequestLog{Sequence: e.Sequence, Account: e.Account, Alias: e.Alias, Protocol: e.Protocol, State: e.State, Status: int32(e.Status),
		StartedAt: e.Started, FinishedAt: e.Finished, AttemptsJson: string(e.Attempts), UsageJson: string(e.Usage), PriceVersion: e.PriceVersion, PriceJson: string(e.Price),
		InboundProtocol: e.InboundProtocol, AccountReference: accountReference(labels, e.Account, e.AccountName), Tps: e.TPS,
		PriceName: e.PriceName, Amount: e.Amount, BillingCurrency: e.BillingCurrency,
	}
	if msg.InboundProtocol == "" {
		msg.InboundProtocol = e.Protocol
		if e.Protocol == "agent" || e.Protocol == "responses.websocket" {
			msg.InboundProtocol = "responses"
		}
	}
	if e.Upstream != nil {
		u := e.Upstream
		msg.Upstream = &v1.RequestUpstream{ChannelId: u.Channel, ChannelName: u.ChannelName, Model: u.Model, Protocol: u.Protocol, KeyName: u.KeyName}
	}
	msg.InputTokens, msg.OutputTokens, msg.CacheHitRate = loggedTokenUsage(e.Usage)
	return msg
}

func loggedTokenUsage(raw json.RawMessage) (input, output *int64, cacheHitRate *float64) {
	var usage requestlog.Usage
	if len(raw) == 0 || json.Unmarshal(raw, &usage) != nil {
		return nil, nil, nil
	}
	if usage.Input != nil && usage.Cached != nil && *usage.Input > 0 && *usage.Cached >= 0 && *usage.Cached <= *usage.Input {
		rate := float64(*usage.Cached) / float64(*usage.Input)
		cacheHitRate = &rate
	}
	return usage.Input, usage.Output, cacheHitRate
}

func (s *Server) ListRequestLogs(ctx context.Context, req *connect.Request[v1.ListRequestLogsRequest]) (*connect.Response[v1.ListRequestLogsResponse], error) {
	if _, err := s.admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	filter := requestFilter(req.Msg.Filter)
	if err := prepareRequestLogFilter(&filter, req.Msg.Before, req.Msg.Timezone, req.Msg.CalendarEnd); err != nil {
		return nil, s.rpcError(ctx, err)
	}
	data, err := requestlog.New(s.Auth.DB).Snapshot(ctx, filter, req.Msg.Before)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	msg := &v1.ListRequestLogsResponse{Cursor: data.Cursor, NextBefore: data.Next, Stats: asRequestStats(data)}
	var ids []string
	for _, entries := range [][]requestlog.Entry{data.Entries, data.Running} {
		for _, item := range entries {
			ids = append(ids, item.Account)
		}
	}
	labels, err := s.accountLabels(ctx, ids)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	for _, item := range data.Entries {
		msg.Entries = append(msg.Entries, asRequest(item, labels))
	}
	for _, item := range data.Running {
		msg.Running = append(msg.Running, asRequest(item, labels))
	}
	return connect.NewResponse(msg), nil
}

func prepareRequestLogFilter(filter *requestlog.Filter, before int64, zone, end string) error {
	if !validRange(filter.From, filter.Until) || before < 0 || len(zone) > 100 {
		return agent.ErrInvalid
	}
	if zone == "" && end == "" {
		return nil
	}
	if zone == "" {
		zone = "UTC"
	}
	location, err := time.LoadLocation(zone)
	if err != nil {
		return agent.ErrInvalid
	}
	filter.CalendarFrom, filter.CalendarUntil, err = requestlog.CalendarBounds(location, end, *filter, time.Now())
	if err != nil {
		return agent.ErrInvalid
	}
	return nil
}

func asRequestStats(data requestlog.Snapshot) *v1.RequestStats {
	stats := &v1.RequestStats{Count: data.Count, Succeeded: data.Succeeded, Tokens: data.Tokens, P95Ms: data.P95}
	for _, hour := range data.Hours {
		stats.Hours = append(stats.Hours, &v1.UsageHour{Start: hour.Start, Count: hour.Count, Tokens: hour.Tokens})
	}
	for _, day := range data.Days {
		stats.Days = append(stats.Days, &v1.UsageDay{Date: day.Date, Count: day.Count, Tokens: day.Tokens})
	}
	return stats
}

func (s *Server) WatchRequestLogs(ctx context.Context, req *connect.Request[v1.WatchRequestLogsRequest], stream *connect.ServerStream[v1.WatchRequestLogsResponse]) error {
	if _, err := s.admin(ctx, req.Header()); err != nil {
		return err
	}
	cursor := req.Msg.After
	if cursor < 0 {
		return s.rpcError(ctx, agent.ErrInvalid)
	}
	store := requestlog.New(s.Auth.DB)
	if err := stream.Send(&v1.WatchRequestLogsResponse{Cursor: cursor}); err != nil {
		return err
	}
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	speeds := time.NewTicker(time.Second)
	defer speeds.Stop()
	heartbeat := time.NewTicker(10 * time.Second)
	defer heartbeat.Stop()
	pollCtx := entstore.WithoutDebugLogging(ctx)
	for {
		changes, err := store.Updates(pollCtx, cursor)
		if err != nil {
			return s.rpcError(ctx, err)
		}
		var ids []string
		for _, change := range changes {
			if change.Entry != nil {
				ids = append(ids, change.Entry.Account)
			}
		}
		labels, err := s.accountLabels(ctx, ids)
		if err != nil {
			return s.rpcError(ctx, err)
		}
		for _, change := range changes {
			msg := &v1.WatchRequestLogsResponse{Cursor: change.Cursor, Reset_: change.Reset}
			if change.Entry != nil {
				msg.Entry = asRequest(*change.Entry, labels)
			}
			if err := stream.Send(msg); err != nil {
				return err
			}
			cursor = change.Cursor
			if change.Reset {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-heartbeat.C:
			if _, err := s.admin(ctx, req.Header()); err != nil {
				return err
			}
			if err := stream.Send(&v1.WatchRequestLogsResponse{Cursor: cursor}); err != nil {
				return err
			}
		case <-speeds.C:
			if s.Relay != nil {
				msg := &v1.WatchRequestLogsResponse{Cursor: cursor, SpeedSample: true}
				for seq, rate := range s.Relay.LiveRequestSpeeds() {
					msg.Speeds = append(msg.Speeds, &v1.RequestLogSpeed{Sequence: seq, Cps: rate})
				}
				if err := stream.Send(msg); err != nil {
					return err
				}
			}
		case <-tick.C:
		}
	}
}

func (s *Server) ClearRequestLogs(ctx context.Context, req *connect.Request[v1.ClearRequestLogsRequest]) (*connect.Response[v1.ClearRequestLogsResponse], error) {
	actor, err := s.adminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	from, until := req.Msg.From, req.Msg.Until
	if until <= from || from < 0 {
		return nil, s.rpcError(ctx, agent.ErrInvalid)
	}
	msg := &v1.ClearRequestLogsResponse{}
	err = s.Auth.DB.Write(ctx, func(tx *ent.Tx) error {
		removed, err := requestlog.New(s.Auth.DB).Clear(ctx, tx, from, until)
		if err != nil {
			return err
		}
		msg.Removed = removed
		return audit.Record(ctx, tx, actor, "requests.clear", "requests", nil, nil, map[string]int64{"from": from, "until": until, "removed": removed})
	})
	return response(msg, s.rpcError(ctx, err))
}

func (s *Server) ListAudit(ctx context.Context, req *connect.Request[v1.ListAuditRequest]) (*connect.Response[v1.ListAuditResponse], error) {
	if _, err := s.admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	f := auditFilter(req.Msg.Filter, req.Msg.Before)
	if !validRange(f.From, f.Until) || f.Before < 0 {
		return nil, s.rpcError(ctx, agent.ErrInvalid)
	}
	msg := &v1.ListAuditResponse{}
	var entries []audit.Entry
	err := audit.Entries(ctx, s.Auth.DB, f, 51, func(e audit.Entry) error {
		if len(entries) == 50 {
			msg.NextBefore = entries[49].Sequence
			return nil
		}
		entries = append(entries, e)
		return nil
	})
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	var ids []string
	for _, entry := range entries {
		ids = append(ids, entry.Actor, entry.Identity)
		if strings.HasPrefix(entry.Action, "account.") {
			ids = append(ids, entry.Target)
		}
	}
	labels, err := s.accountLabels(ctx, ids)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	for _, e := range entries {
		entry := &v1.AuditEntry{Sequence: e.Sequence, Actor: e.Actor, Identity: e.Identity, Action: e.Action, Target: e.Target, CreatedAt: e.At,
			BeforeJson: string(e.Before), AfterJson: string(e.After), DetailsJson: string(e.Details), Result: e.Result}
		entry.ActorAccount = auditAccount(labels, e.Actor, e.ActorName)
		entry.IdentityAccount = auditAccount(labels, e.Identity, e.IdentityName)
		if strings.HasPrefix(entry.Action, "account.") {
			snapshot := e.TargetName
			for _, raw := range [][]byte{e.After, e.Before} {
				if snapshot != "" {
					break
				}
				var value struct {
					DisplayName string `json:"display_name"`
					Email       string
				}
				if json.Unmarshal(raw, &value) == nil {
					snapshot = value.DisplayName
					if snapshot == "" {
						snapshot = value.Email
					}
				}
			}
			entry.TargetAccount = accountReference(labels, entry.Target, snapshot)
		}
		msg.Entries = append(msg.Entries, entry)
	}
	return connect.NewResponse(msg), nil
}

func (s *Server) GetLogRetention(ctx context.Context, req *connect.Request[v1.GetLogRetentionRequest]) (*connect.Response[v1.GetLogRetentionResponse], error) {
	if _, err := s.admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	msg := &v1.GetLogRetentionResponse{}
	err := s.Auth.DB.Read(ctx, func(tx *ent.Tx) error {
		request, err := tx.RequestSetting.Query().Only(ctx)
		if err != nil {
			return err
		}
		audit, err := tx.AuditSetting.Query().Only(ctx)
		if err != nil {
			return err
		}
		msg.RequestDays, msg.RequestCount, msg.RecordBodies = int32(request.Days), int32(request.MaxEntries), request.RecordBodies
		msg.BodyLimitBytes = request.BodyLimitBytes
		msg.AuditDays = int32(audit.Days)
		return nil
	})
	return response(msg, s.rpcError(ctx, err))
}

func (s *Server) SetLogRetention(ctx context.Context, req *connect.Request[v1.SetLogRetentionRequest]) (*connect.Response[v1.SetLogRetentionResponse], error) {
	actor, err := s.adminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	m := req.Msg
	for _, limit := range []struct {
		value *int32
		max   int32
	}{{m.RequestDays, 3650}, {m.AuditDays, 3650}, {m.RequestCount, 1000000}} {
		if limit.value != nil && (*limit.value < 1 || *limit.value > limit.max) {
			return nil, s.rpcError(ctx, agent.ErrInvalid)
		}
	}
	if m.BodyLimitBytes != nil && (*m.BodyLimitBytes < 1 || *m.BodyLimitBytes > math.MaxInt32) {
		return nil, s.rpcError(ctx, agent.ErrInvalid)
	}
	err = s.Auth.DB.Write(ctx, func(tx *ent.Tx) error {
		request, err := s.Auth.DB.LockRequestSettings(ctx, tx)
		if err != nil {
			return err
		}
		settings, err := tx.AuditSetting.Query().Only(ctx)
		if err != nil {
			return err
		}
		days, count, recordBodies, auditDays := request.Days, request.MaxEntries, request.RecordBodies, settings.Days
		bodyLimit := request.BodyLimitBytes
		before := map[string]any{"request_days": days, "request_count": count, "audit_days": auditDays, "record_bodies": recordBodies, "body_limit_bytes": bodyLimit}
		if m.RequestDays != nil {
			days = int64(*m.RequestDays)
		}
		if m.RequestCount != nil {
			count = int64(*m.RequestCount)
		}
		if m.AuditDays != nil {
			auditDays = int64(*m.AuditDays)
		}
		if m.RecordBodies != nil {
			recordBodies = *m.RecordBodies
		}
		if m.BodyLimitBytes != nil {
			bodyLimit = *m.BodyLimitBytes
		}
		after := map[string]any{"request_days": days, "request_count": count, "audit_days": auditDays, "record_bodies": recordBodies, "body_limit_bytes": bodyLimit}
		if err := tx.RequestSetting.UpdateOneID(request.ID).SetDays(days).SetMaxEntries(count).SetRecordBodies(recordBodies).SetBodyLimitBytes(bodyLimit).Exec(ctx); err != nil {
			return err
		}
		if err := tx.AuditSetting.UpdateOneID(settings.ID).SetDays(auditDays).Exec(ctx); err != nil {
			return err
		}
		if days != request.Days || count != request.MaxEntries {
			if err := requestlog.New(s.Auth.DB).Prune(ctx, tx); err != nil {
				return err
			}
		}
		if auditDays != settings.Days {
			if _, err := tx.AuditEntry.Delete().Where(auditentry.CreatedAtLT(time.Now().Add(-time.Duration(auditDays) * 24 * time.Hour).UnixMilli())).Exec(ctx); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, actor, "logs.retention.update", "logs", before, after, nil)
	})
	return response(&v1.SetLogRetentionResponse{}, s.rpcError(ctx, err))
}

func (s *Server) ExportRequestLogs(ctx context.Context, req *connect.Request[v1.ExportRequestLogsRequest], stream *connect.ServerStream[v1.ExportRequestLogsResponse]) error {
	if _, err := s.admin(ctx, req.Header()); err != nil {
		return err
	}
	f := requestFilter(req.Msg.Filter)
	if !validRange(f.From, f.Until) || f.Until == 0 {
		return s.rpcError(ctx, agent.ErrInvalid)
	}
	return s.rpcError(ctx, exportJSONL(func(enc *json.Encoder) error {
		return requestlog.New(s.Auth.DB).Export(ctx, f, func(e requestlog.Entry) error { return enc.Encode(e) })
	}, func(data []byte) error { return stream.Send(&v1.ExportRequestLogsResponse{Jsonl: data}) }))
}

func (s *Server) ExportAudit(ctx context.Context, req *connect.Request[v1.ExportAuditRequest], stream *connect.ServerStream[v1.ExportAuditResponse]) error {
	if _, err := s.admin(ctx, req.Header()); err != nil {
		return err
	}
	f := auditFilter(req.Msg.Filter, 0)
	if !validRange(f.From, f.Until) || f.Until == 0 {
		return s.rpcError(ctx, agent.ErrInvalid)
	}
	return s.rpcError(ctx, exportJSONL(func(enc *json.Encoder) error {
		return audit.Entries(ctx, s.Auth.DB, f, -1, func(e audit.Entry) error { return enc.Encode(e) })
	}, func(data []byte) error { return stream.Send(&v1.ExportAuditResponse{Jsonl: data}) }))
}

// Release the SQLite read snapshot before waiting on a client's network connection.
func exportJSONL(snapshot func(*json.Encoder) error, send func([]byte) error) error {
	file, err := os.CreateTemp("", "clara-export-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := snapshot(json.NewEncoder(file)); err != nil {
		return err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	buffer := make([]byte, 64*1024)
	for {
		n, err := file.Read(buffer)
		if n > 0 {
			if sendErr := send(buffer[:n]); sendErr != nil {
				return sendErr
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (s *Server) GetRequestLogBody(ctx context.Context, req *connect.Request[v1.GetRequestLogBodyRequest]) (*connect.Response[v1.GetRequestLogBodyResponse], error) {
	if _, err := s.admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	if req.Msg.Sequence <= 0 || (req.Msg.Direction != "input" && req.Msg.Direction != "output") {
		return nil, s.rpcError(ctx, agent.ErrInvalid)
	}
	body, err := requestlog.New(s.Auth.DB).Body(ctx, req.Msg.Sequence, req.Msg.Direction)
	if err != nil {
		return nil, s.rpcError(ctx, err)
	}
	result := connect.NewResponse(&v1.GetRequestLogBodyResponse{State: body.State, Format: body.Format, Body: body.Data})
	result.Header().Set("Cache-Control", "private, no-store")
	return result, nil
}
