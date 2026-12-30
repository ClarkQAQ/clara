package requestlog

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/requestbody"
	"clara/ent/cloud/requestchange"
	"clara/ent/cloud/requestlog"
	entsql "entgo.io/ent/dialect/sql"
)

func filteredEntLogs(query *ent.RequestLogQuery, filter Filter) *ent.RequestLogQuery {
	return filterEntLogs(query.Where(requestlog.FinishedAtGT(0)), filter)
}

func filterEntLogs(query *ent.RequestLogQuery, filter Filter) *ent.RequestLogQuery {
	query.Where(requestlog.CreatedAtGTE(filter.From))
	if filter.Until != 0 {
		query.Where(requestlog.CreatedAtLT(filter.Until))
	}
	if filter.Account != "" {
		query.Where(requestlog.AccountIDEQ(filter.Account))
	}
	if filter.Model != "" {
		query.Where(requestlog.AliasEQ(filter.Model))
	}
	if filter.Kind != "" {
		query.Where(requestlog.KindEQ(filter.Kind))
	}
	if filter.State != "" {
		query.Where(requestlog.StateEQ(filter.State))
	}
	switch filter.Source {
	case "agent", "tool":
		query.Where(requestlog.ProtocolEQ(filter.Source))
	case "api":
		query.Where(requestlog.ProtocolIn(apiProtocols...))
	case "other":
		query.Where(requestlog.ProtocolNotIn("agent", "tool"), requestlog.ProtocolNotIn(apiProtocols...))
	}
	return query
}

func entEntry(row *ent.RequestLog) (Entry, error) {
	entry := Entry{
		Sequence: row.ID, Account: row.AccountID, AccountName: row.AccountName, InboundProtocol: row.InboundProtocol,
		TPS: row.Tps, Kind: row.Kind, Alias: row.Alias, Protocol: row.Protocol, State: row.State, Status: int(row.Status),
		Started: row.CreatedAt, Finished: row.FinishedAt, Attempts: row.Attempts, Usage: row.Usage,
		RetryStartedAt: row.RetryStartedAt, PriorFailedMs: row.PriorFailedMs,
		PriceVersion: row.PriceVersion, Price: row.Price, PriceName: row.PriceName, BillingCurrency: row.BillingCurrency,
		Amount: row.Amount, BalanceAmount: row.BalanceAmount,
	}
	if len(row.Upstream) != 0 {
		err := json.Unmarshal(row.Upstream, &entry.Upstream)
		return entry, err
	}
	if entry.State == "succeeded" {
		var previous []Attempt
		if json.Unmarshal(entry.Attempts, &previous) == nil && len(previous) > 0 {
			last := previous[len(previous)-1]
			if last.Result == "succeeded" {
				entry.Upstream = &Upstream{Channel: last.Channel, ChannelName: last.ChannelName,
					KeyID: last.KeyID, KeyName: last.KeyName, Model: last.Model, Protocol: last.Protocol}
			}
		}
	}
	return entry, nil
}

func entEntries(rows []*ent.RequestLog) ([]Entry, error) {
	var entries []Entry
	for _, row := range rows {
		entry, err := entEntry(row)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func (s Store) Snapshot(ctx context.Context, filter Filter, before int64) (Snapshot, error) {
	return s.snapshot(ctx, filter, before, false)
}

func (s Store) SnapshotAccount(ctx context.Context, account string, filter Filter, before int64) (Snapshot, error) {
	if account == "" {
		return Snapshot{}, errors.New("Account is required to query request logs")
	}
	filter.Account = account
	return s.snapshot(ctx, filter, before, true)
}

var accountLogFields = []string{
	requestlog.FieldID, requestlog.FieldAccountID, requestlog.FieldAlias, requestlog.FieldProtocol, requestlog.FieldKind,
	requestlog.FieldState, requestlog.FieldCreatedAt, requestlog.FieldFinishedAt, requestlog.FieldUsage,
	requestlog.FieldBalanceAmount, requestlog.FieldBillingCurrency,
}

func (s Store) snapshot(ctx context.Context, filter Filter, before int64, accountOnly bool) (out Snapshot, err error) {
	err = s.DB.Read(ctx, func(tx *ent.Tx) error {
		if !filter.HistoryOnly {
			runningQuery := tx.RequestLog.Query().Where(requestlog.FinishedAtEQ(0))
			if accountOnly {
				filterEntLogs(runningQuery, filter).Select(accountLogFields...)
			} else {
				settings, err := tx.RequestSetting.Get(ctx, 1)
				if err != nil {
					return err
				}
				latest, err := tx.RequestChange.Query().Order(requestchange.ByID(entsql.OrderDesc())).FirstID(ctx)
				if err != nil && !ent.IsNotFound(err) {
					return err
				}
				out.Cursor = max(settings.CursorFloor, latest)
			}
			running, err := runningQuery.Order(requestlog.ByID(entsql.OrderDesc())).All(ctx)
			if err != nil {
				return err
			}
			out.Running, err = entEntries(running)
			if err != nil {
				return err
			}
		}
		query := filteredEntLogs(tx.RequestLog.Query(), filter)
		page := query.Clone().Order(requestlog.ByID(entsql.OrderDesc())).Limit(51)
		if accountOnly {
			page.Select(accountLogFields...)
		}
		if before != 0 {
			page.Where(requestlog.IDLT(before))
		}
		rows, err := page.All(ctx)
		if err != nil {
			return err
		}
		out.Entries, err = entEntries(rows)
		if err != nil {
			return err
		}
		if len(out.Entries) > 50 {
			out.Entries = out.Entries[:50]
			out.Next = out.Entries[len(out.Entries)-1].Sequence
		}
		if filter.HistoryOnly || filter.OmitStatistics {
			return nil
		}
		return entLogStats(ctx, query, filter, &out)
	})
	return out, err
}

func entLogStats(ctx context.Context, query *ent.RequestLogQuery, filter Filter, out *Snapshot) error {
	dayIndices := make(map[string]int)
	hours := make(map[int64]Hour)
	for day := filter.CalendarFrom; !day.IsZero() && day.Before(filter.CalendarUntil); day = day.AddDate(0, 0, 1) {
		date := day.Format(time.DateOnly)
		dayIndices[date] = len(out.Days)
		out.Days = append(out.Days, Day{Date: date})
	}
	var durations []int64
	const batch = 2048
	stats := query.Clone().Select(requestlog.FieldID, requestlog.FieldCreatedAt, requestlog.FieldFinishedAt,
		requestlog.FieldTokens, requestlog.FieldState).Order(requestlog.ByID()).Limit(batch)
	for cursor := int64(0); ; {
		rows, err := stats.Clone().Where(requestlog.IDGT(cursor)).All(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			cursor = row.ID
			out.Count++
			if row.State == "succeeded" {
				out.Succeeded++
			}
			var tokens int64
			if row.Tokens != nil {
				tokens = *row.Tokens
				out.Tokens += tokens
			}
			durations = append(durations, max(0, row.FinishedAt-row.CreatedAt))
			if filter.CalendarFrom.IsZero() {
				start := row.CreatedAt / 3600000 * 3600000
				hour := hours[start]
				hour.Start, hour.Count, hour.Tokens = start, hour.Count+1, hour.Tokens+tokens
				hours[start] = hour
			} else {
				date := time.UnixMilli(row.CreatedAt).In(filter.CalendarFrom.Location()).Format(time.DateOnly)
				if index, exists := dayIndices[date]; exists {
					out.Days[index].Count++
					out.Days[index].Tokens += tokens
				}
			}
		}
		if len(rows) < batch {
			break
		}
	}
	if len(durations) != 0 {
		slices.Sort(durations)
		out.P95 = durations[len(durations)-(len(durations)/20)-1]
	}
	for _, hour := range hours {
		out.Hours = append(out.Hours, hour)
	}
	slices.SortFunc(out.Hours, func(first, second Hour) int {
		switch {
		case first.Start < second.Start:
			return -1
		case first.Start > second.Start:
			return 1
		default:
			return 0
		}
	})
	return nil
}

func (s Store) Updates(ctx context.Context, after int64) (updates []Update, err error) {
	err = s.DB.Read(ctx, func(tx *ent.Tx) error {
		settings, err := tx.RequestSetting.Get(ctx, 1)
		if err != nil {
			return err
		}
		if after < settings.CursorFloor {
			updates = []Update{{Cursor: settings.CursorFloor, Reset: true}}
			return nil
		}
		changes, err := tx.RequestChange.Query().Where(requestchange.IDGT(after)).Order(requestchange.ByID()).Limit(128).All(ctx)
		if err != nil {
			return err
		}
		var ids []int64
		for _, change := range changes {
			if change.RequestSequence != 0 {
				ids = append(ids, change.RequestSequence)
			}
		}
		entries := make(map[int64]*Entry)
		if len(ids) != 0 {
			rows, err := tx.RequestLog.Query().Where(requestlog.IDIn(ids...)).All(ctx)
			if err != nil {
				return err
			}
			for _, row := range rows {
				entry, err := entEntry(row)
				if err != nil {
					return err
				}
				entries[row.ID] = &entry
			}
		}
		for _, change := range changes {
			updates = append(updates, Update{Cursor: change.ID, Entry: entries[change.RequestSequence], Reset: change.RequestSequence == 0})
		}
		return nil
	})
	return updates, err
}

func (s Store) Body(ctx context.Context, id int64, direction string) (body Body, err error) {
	err = s.DB.Read(ctx, func(tx *ent.Tx) error {
		row, err := tx.RequestLog.Query().Where(requestlog.IDEQ(id)).
			WithRequestBodies(func(query *ent.RequestBodyQuery) {
				query.Where(requestbody.DirectionEQ(requestbody.Direction(direction)))
			}).Only(ctx)
		if err != nil {
			return err
		}
		body = entBody(row, requestbody.Direction(direction))
		return nil
	})
	return body, err
}

func entBody(row *ent.RequestLog, direction requestbody.Direction) Body {
	for _, body := range row.Edges.RequestBodies {
		if body.Direction == direction {
			return Body{State: body.State, Format: body.Format, Data: body.Body}
		}
	}
	return Body{State: StateUnavailable}
}

func (s Store) Export(ctx context.Context, filter Filter, write func(Entry) error) error {
	return s.Download(ctx, filter, false, func(entry Entry, _, _ Body) error { return write(entry) })
}

func (s Store) Download(ctx context.Context, filter Filter, includeBodies bool, write func(Entry, Body, Body) error) error {
	ceiling, err := s.DB.RequestLog.Query().Order(requestlog.ByID(entsql.OrderDesc())).FirstID(ctx)
	if ent.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for ceiling > 0 {
		var rows []*ent.RequestLog
		if err := s.DB.Read(ctx, func(tx *ent.Tx) error {
			query := filteredEntLogs(tx.RequestLog.Query(), filter).
				Where(requestlog.IDLTE(ceiling)).Order(requestlog.ByID(entsql.OrderDesc())).Limit(32)
			if includeBodies {
				query.WithRequestBodies()
			}
			rows, err = query.All(ctx)
			return err
		}); err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		for _, row := range rows {
			entry, err := entEntry(row)
			if err != nil {
				return err
			}
			var input, output Body
			if includeBodies {
				input, output = entBody(row, requestbody.DirectionInput), entBody(row, requestbody.DirectionOutput)
			}
			if err := write(entry, input, output); err != nil {
				return err
			}
		}
		ceiling = rows[len(rows)-1].ID - 1
	}
	return nil
}
