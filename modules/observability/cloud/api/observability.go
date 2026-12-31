package observabilityapi

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"time"

	ent "clara/ent/cloud"
	v1 "clara/internal/rpc/cloud/v1"
	audit "clara/internal/selected/audit/cloud"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/cloud/cloud/endpoint"
	requestlog "clara/internal/selected/observability/cloud"
	store "clara/internal/store/cloud"
	"connectrpc.com/connect"
)

type ObservabilityAPI struct {
	*endpoint.Context
	State *ExportTickets
}

func ValidRange(from, until int64) bool {
	return from >= 0 && (until == 0 || until > from)
}

func RequestFilter(f *v1.LogFilter) requestlog.Filter {
	return requestlog.Filter{From: f.GetFrom(), Until: f.GetUntil(), Account: f.GetAccount(), Model: f.GetModel(), State: f.GetState(), Kind: f.GetKind()}
}

func auditFilter(f *v1.LogFilter, before int64) audit.Filter {
	return audit.Filter{From: f.GetFrom(), Until: f.GetUntil(), Actor: f.GetActor(), Action: f.GetAction(), Before: before}
}

func AsRequest(e requestlog.Entry, labels map[string]string) *v1.RequestLog {
	msg := &v1.RequestLog{Sequence: e.Sequence, Account: e.Account, Alias: e.Alias, Protocol: e.Protocol, State: e.State, Status: int32(e.Status),
		StartedAt: e.Started, FinishedAt: e.Finished, AttemptsJson: string(e.Attempts), UsageJson: string(e.Usage), PriceVersion: e.PriceVersion, PriceJson: string(e.Price),
		RetryStartedAt: e.RetryStartedAt, PriorFailedMs: e.PriorFailedMs,
		InboundProtocol: e.InboundProtocol, AccountReference: AccountReference(labels, e.Account, e.AccountName), Tps: e.TPS,
		PriceName: e.PriceName, Amount: e.Amount, BillingCurrency: e.BillingCurrency, Kind: e.Kind,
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
	msg.InputTokens, msg.OutputTokens, msg.CacheHitRate, msg.Quantity = requestlog.LoggedUsage(e.Usage)
	return msg
}

func (s ObservabilityAPI) ListRequestLogs(ctx context.Context, req *connect.Request[v1.ListRequestLogsRequest]) (*connect.Response[v1.ListRequestLogsResponse], error) {
	if _, err := s.Admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	filter := RequestFilter(req.Msg.Filter)
	filter.HistoryOnly = req.Msg.HistoryOnly
	if err := PrepareRequestLogFilter(&filter, req.Msg.Before, req.Msg.Timezone, req.Msg.CalendarEnd); err != nil {
		return nil, s.RPCError(ctx, err)
	}
	data, err := requestlog.New(s.Auth.DB).Snapshot(ctx, filter, req.Msg.Before)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	msg := &v1.ListRequestLogsResponse{Cursor: data.Cursor, NextBefore: data.Next}
	if !filter.HistoryOnly {
		msg.Stats = AsRequestStats(data)
	}
	var ids []string
	for _, entries := range [][]requestlog.Entry{data.Entries, data.Running} {
		for _, item := range entries {
			ids = append(ids, item.Account)
		}
	}
	labels, err := s.AccountLabels(ctx, ids)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	for _, item := range data.Entries {
		msg.Entries = append(msg.Entries, AsRequest(item, labels))
	}
	for _, item := range data.Running {
		msg.Running = append(msg.Running, AsRequest(item, labels))
	}
	return connect.NewResponse(msg), nil
}

func PrepareRequestLogFilter(filter *requestlog.Filter, before int64, zone, end string) error {
	if !ValidRange(filter.From, filter.Until) || before < 0 || len(zone) > 100 {
		return host.ErrInvalid
	}
	if zone == "" && end == "" {
		return nil
	}
	if zone == "" {
		zone = "UTC"
	}
	location, err := time.LoadLocation(zone)
	if err != nil {
		return host.ErrInvalid
	}
	filter.CalendarFrom, filter.CalendarUntil, err = requestlog.CalendarBounds(location, end, *filter, time.Now())
	if err != nil {
		return host.ErrInvalid
	}
	return nil
}

func AsRequestStats(data requestlog.Snapshot) *v1.RequestStats {
	stats := &v1.RequestStats{Count: data.Count, Succeeded: data.Succeeded, Tokens: data.Tokens, P95Ms: data.P95}
	for _, hour := range data.Hours {
		stats.Hours = append(stats.Hours, &v1.UsageHour{Start: hour.Start, Count: hour.Count, Tokens: hour.Tokens})
	}
	for _, day := range data.Days {
		stats.Days = append(stats.Days, &v1.UsageDay{Date: day.Date, Count: day.Count, Tokens: day.Tokens})
	}
	return stats
}

func (s ObservabilityAPI) WatchRequestLogs(ctx context.Context, req *connect.Request[v1.WatchRequestLogsRequest], stream *connect.ServerStream[v1.WatchRequestLogsResponse]) error {
	return s.StreamRequestLogs(ctx, req, stream.Send)
}

func (s ObservabilityAPI) StreamRequestLogs(ctx context.Context, req *connect.Request[v1.WatchRequestLogsRequest], send func(*v1.WatchRequestLogsResponse) error) error {
	if _, err := s.Admin(ctx, req.Header()); err != nil {
		return err
	}
	cursor := req.Msg.After
	if cursor < 0 {
		return s.RPCError(ctx, host.ErrInvalid)
	}
	logs := requestlog.New(s.Auth.DB)
	if err := send(&v1.WatchRequestLogsResponse{Cursor: cursor}); err != nil {
		return err
	}
	wake, stop := s.Auth.DB.WatchRequestChanges()
	defer stop()
	var speeds <-chan time.Time
	var hadSpeeds bool
	heartbeat := time.NewTicker(10 * time.Second)
	defer heartbeat.Stop()
	readCtx := store.WithoutDebugLogging(ctx)
	for {
		changes, err := logs.Updates(readCtx, cursor)
		if err != nil {
			return s.RPCError(ctx, err)
		}
		var ids []string
		for _, change := range changes {
			if change.Entry != nil {
				ids = append(ids, change.Entry.Account)
			}
		}
		labels, err := s.AccountLabels(ctx, ids)
		if err != nil {
			return s.RPCError(ctx, err)
		}
		for _, change := range changes {
			msg := &v1.WatchRequestLogsResponse{Cursor: change.Cursor, Reset_: change.Reset}
			if change.Entry != nil {
				msg.Entry = AsRequest(*change.Entry, labels)
			}
			if err := send(msg); err != nil {
				return err
			}
			cursor = change.Cursor
			if change.Reset {
				return nil
			}
		}
		if len(changes) > 0 {
			continue
		}
		if speeds == nil && s.Relay != nil {
			speeds = time.After(time.Second)
		}
	wait:
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-heartbeat.C:
				if _, err := s.Admin(ctx, req.Header()); err != nil {
					return err
				}
				if err := send(&v1.WatchRequestLogsResponse{Cursor: cursor}); err != nil {
					return err
				}
			case <-speeds:
				speeds = nil
				rates := s.Relay.LiveRequestSpeeds()
				if len(rates) == 0 && !hadSpeeds {
					continue
				}
				hadSpeeds = len(rates) > 0
				if hadSpeeds {
					speeds = time.After(time.Second)
				}
				msg := &v1.WatchRequestLogsResponse{Cursor: cursor, SpeedSample: true}
				for seq, rate := range rates {
					msg.Speeds = append(msg.Speeds, &v1.RequestLogSpeed{Sequence: seq, Cps: rate})
				}
				if err := send(msg); err != nil {
					return err
				}
			case <-wake:
				break wait
			}
		}
	}
}

func (s ObservabilityAPI) ClearRequestLogs(ctx context.Context, req *connect.Request[v1.ClearRequestLogsRequest]) (*connect.Response[v1.ClearRequestLogsResponse], error) {
	actor, err := s.AdminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	from, until := req.Msg.From, req.Msg.Until
	if until <= from || from < 0 {
		return nil, s.RPCError(ctx, host.ErrInvalid)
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
	return endpoint.Response(msg, s.RPCError(ctx, err))
}

func (s ObservabilityAPI) ListAudit(ctx context.Context, req *connect.Request[v1.ListAuditRequest]) (*connect.Response[v1.ListAuditResponse], error) {
	if _, err := s.Admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	f := auditFilter(req.Msg.Filter, req.Msg.Before)
	if !ValidRange(f.From, f.Until) || f.Before < 0 {
		return nil, s.RPCError(ctx, host.ErrInvalid)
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
		return nil, s.RPCError(ctx, err)
	}
	var ids []string
	for _, entry := range entries {
		ids = append(ids, entry.Actor, entry.Identity)
		if strings.HasPrefix(entry.Action, "account.") {
			ids = append(ids, entry.Target)
		}
	}
	labels, err := s.AccountLabels(ctx, ids)
	if err != nil {
		return nil, s.RPCError(ctx, err)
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
			entry.TargetAccount = AccountReference(labels, entry.Target, snapshot)
		}
		msg.Entries = append(msg.Entries, entry)
	}
	return connect.NewResponse(msg), nil
}

func (s ObservabilityAPI) GetLogRetention(ctx context.Context, req *connect.Request[v1.GetLogRetentionRequest]) (*connect.Response[v1.GetLogRetentionResponse], error) {
	if _, err := s.Admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	msg := &v1.GetLogRetentionResponse{}
	err := s.Auth.DB.Read(ctx, func(tx *ent.Tx) error {
		value, err := s.ReadLogRetention(ctx, tx, false)
		if err != nil {
			return err
		}
		msg.RequestDays, msg.RequestCount, msg.RecordBodies = value.RequestDays, value.RequestCount, value.RecordBodies
		msg.BodyLimitBytes, msg.AuditDays = value.BodyLimitBytes, value.AuditDays
		return nil
	})
	return endpoint.Response(msg, s.RPCError(ctx, err))
}

func (s ObservabilityAPI) SetLogRetention(ctx context.Context, req *connect.Request[v1.SetLogRetentionRequest]) (*connect.Response[v1.SetLogRetentionResponse], error) {
	actor, err := s.AdminActor(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	m := req.Msg
	err = s.Auth.DB.Write(ctx, func(tx *ent.Tx) error {
		before, err := s.ReadLogRetention(ctx, tx, true)
		if err != nil {
			return err
		}
		after := before
		if m.RequestDays != nil {
			after.RequestDays = *m.RequestDays
		}
		if m.RequestCount != nil {
			after.RequestCount = *m.RequestCount
		}
		if m.AuditDays != nil {
			after.AuditDays = *m.AuditDays
		}
		if m.RecordBodies != nil {
			after.RecordBodies = *m.RecordBodies
		}
		if m.BodyLimitBytes != nil {
			after.BodyLimitBytes = *m.BodyLimitBytes
		}
		if err := s.WriteLogRetention(ctx, tx, before, after); err != nil {
			return err
		}
		return audit.Record(ctx, tx, actor, "logs.retention.update", "logs", before, after, nil)
	})
	return endpoint.Response(&v1.SetLogRetentionResponse{}, s.RPCError(ctx, err))
}

func (s ObservabilityAPI) ExportRequestLogs(ctx context.Context, req *connect.Request[v1.ExportRequestLogsRequest], stream *connect.ServerStream[v1.ExportRequestLogsResponse]) error {
	if _, err := s.Admin(ctx, req.Header()); err != nil {
		return err
	}
	f := RequestFilter(req.Msg.Filter)
	if !ValidRange(f.From, f.Until) || f.Until == 0 {
		return s.RPCError(ctx, host.ErrInvalid)
	}
	return s.RPCError(ctx, exportJSONL(func(enc *json.Encoder) error {
		return requestlog.New(s.Auth.DB).Export(ctx, f, func(e requestlog.Entry) error { return enc.Encode(e) })
	}, func(data []byte) error { return stream.Send(&v1.ExportRequestLogsResponse{Jsonl: data}) }))
}

func (s ObservabilityAPI) ExportAudit(ctx context.Context, req *connect.Request[v1.ExportAuditRequest], stream *connect.ServerStream[v1.ExportAuditResponse]) error {
	if _, err := s.Admin(ctx, req.Header()); err != nil {
		return err
	}
	f := auditFilter(req.Msg.Filter, 0)
	if !ValidRange(f.From, f.Until) || f.Until == 0 {
		return s.RPCError(ctx, host.ErrInvalid)
	}
	return s.RPCError(ctx, exportJSONL(func(enc *json.Encoder) error {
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

func (s ObservabilityAPI) GetRequestLogBody(ctx context.Context, req *connect.Request[v1.GetRequestLogBodyRequest]) (*connect.Response[v1.GetRequestLogBodyResponse], error) {
	if _, err := s.Admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	if req.Msg.Sequence <= 0 || (req.Msg.Direction != "input" && req.Msg.Direction != "output") {
		return nil, s.RPCError(ctx, host.ErrInvalid)
	}
	body, err := requestlog.New(s.Auth.DB).Body(ctx, req.Msg.Sequence, req.Msg.Direction)
	if err != nil {
		return nil, s.RPCError(ctx, err)
	}
	result := connect.NewResponse(&v1.GetRequestLogBodyResponse{State: body.State, Format: body.Format, Body: body.Data})
	result.Header().Set("Cache-Control", "private, no-store")
	return result, nil
}
