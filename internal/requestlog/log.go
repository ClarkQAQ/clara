package requestlog

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"clara-cloud/internal/db"
)

type Entry struct {
	Sequence        int64           `json:"sequence"`
	Account         string          `json:"account"`
	AccountName     string          `json:"account_name,omitempty"`
	InboundProtocol string          `json:"inbound_protocol,omitempty"`
	Upstream        *Upstream       `json:"upstream,omitempty"`
	TPS             *float64        `json:"tps,omitempty"`
	Alias           string          `json:"model"`
	Protocol        string          `json:"protocol"`
	State           string          `json:"state"`
	Status          int             `json:"status"`
	Started         int64           `json:"started_at"`
	Finished        int64           `json:"finished_at,omitempty"`
	Attempts        json.RawMessage `json:"attempts"`
	Usage           json.RawMessage `json:"usage,omitempty"`
	PriceVersion    int64           `json:"price_version,omitempty"`
	Price           json.RawMessage `json:"price,omitempty"`
}

type Upstream struct {
	Channel     string `json:"channel"`
	ChannelName string `json:"channel_name,omitempty"`
	KeyID       string `json:"key_id,omitempty"`
	KeyName     string `json:"key_name,omitempty"`
	Model       string `json:"model"`
	Protocol    string `json:"protocol"`
}
type AttemptError struct {
	At         int64  `json:"at"`
	DurationMs int64  `json:"duration_ms"`
	Status     int    `json:"status,omitempty"`
	Code       string `json:"code"`
	Message    string `json:"message,omitempty"`
}
type Attempt struct {
	Channel     string         `json:"channel"`
	KeyID       string         `json:"key_id,omitempty"`
	Model       string         `json:"model"`
	Protocol    string         `json:"protocol"`
	Status      int            `json:"status,omitempty"`
	Result      string         `json:"result"`
	ChannelName string         `json:"channel_name,omitempty"`
	KeyName     string         `json:"key_name,omitempty"`
	DurationMs  int64          `json:"duration_ms,omitempty"`
	Errors      []AttemptError `json:"errors,omitempty"`
}

type Usage struct {
	Input  *int64 `json:"input_tokens,omitempty"`
	Cached *int64 `json:"cached_tokens,omitempty"`
	Output *int64 `json:"output_tokens,omitempty"`
	Total  *int64 `json:"total_tokens,omitempty"`
}

type Store struct{ DB *db.Store }

func New(root *db.Store) Store { return Store{root.For(db.Requests)} }

func (s Store) Start(ctx context.Context, account, alias, protocol string, priceVersion int64, price json.RawMessage) (int64, error) {
	id, _, err := s.StartObserved(ctx, Entry{Account: account, Alias: alias, Protocol: protocol, PriceVersion: priceVersion, Price: price}, Body{}, 0)
	return id, err
}

func (s Store) StartObserved(ctx context.Context, e Entry, input Body, limit int) (int64, bool, error) {
	var id int64
	var enabled bool
	if e.Started == 0 {
		e.Started = time.Now().UnixMilli()
	}
	err := s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `INSERT INTO request_logs(account_id,account_name,alias,protocol,inbound_protocol,state,created_at,price_version,price)
		VALUES(?,?,?,?,?,'running',?,?,nullif(?,'')) RETURNING sequence`, e.Account, e.AccountName, e.Alias, e.Protocol, e.InboundProtocol, e.Started, e.PriceVersion, string(e.Price)).Scan(&id)
		if err != nil {
			return err
		}
		if limit > 0 {
			if err := tx.QueryRowContext(ctx, "SELECT record_bodies FROM request_settings").Scan(&enabled); err != nil {
				return err
			}
			if !enabled {
				input.State = "disabled"
			} else if len(input.Data) > limit {
				input.State = "too_large"
			}
			if input.State != "saved" {
				input.Data = nil
			}
			if err := saveBody(ctx, tx, id, "input", input); err != nil {
				return err
			}
			state := "disabled"
			if enabled {
				state = "pending"
			}
			if err := saveBody(ctx, tx, id, "output", Body{State: state}); err != nil {
				return err
			}
		}
		return change(ctx, tx, id)
	})
	if err != nil {
		return 0, false, err
	}
	return id, enabled, nil
}

func (s Store) Finish(ctx context.Context, id int64, state string, status int, attempts []Attempt, usage *Usage) error {
	return s.FinishObserved(ctx, id, state, status, attempts, usage, nil, nil, nil)
}

func (s Store) FinishObserved(ctx context.Context, id int64, state string, status int, attempts []Attempt, usage *Usage, upstream *Upstream, tps *float64, output *Body) error {
	if attempts == nil {
		attempts = []Attempt{}
	}
	attemptJSON, err := json.Marshal(attempts)
	if err != nil {
		return err
	}
	var usageJSON string
	var tokens *int64
	if usage != nil {
		raw, err := json.Marshal(usage)
		if err != nil {
			return err
		}
		usageJSON = string(raw)
		tokens = usage.Total
		if tokens == nil && usage.Input != nil && usage.Output != nil {
			total := *usage.Input + *usage.Output
			tokens = &total
		}
	}
	var upstreamJSON any
	if upstream != nil {
		raw, err := json.Marshal(upstream)
		if err != nil {
			return err
		}
		upstreamJSON = string(raw)
	}
	return s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE request_logs SET state=?,status=?,finished_at=?,attempts=?,usage=nullif(?,''),tokens=?,upstream=?,tps=?
		WHERE sequence=? AND finished_at=0`, state, status, time.Now().UnixMilli(), string(attemptJSON), usageJSON, tokens, upstreamJSON, tps, id)
		if err != nil {
			return err
		}
		if output != nil {
			if err := saveBody(ctx, tx, id, "output", *output); err != nil {
				return err
			}
		}
		if err := change(ctx, tx, id); err != nil {
			return err
		}
		return Prune(ctx, tx)
	})
}

func (s Store) RecordAttempts(ctx context.Context, id int64, attempts []Attempt) error {
	raw, err := json.Marshal(attempts)
	if err != nil {
		return err
	}
	return s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE request_logs SET attempts=? WHERE sequence=? AND finished_at=0", string(raw), id); err != nil {
			return err
		}
		return change(ctx, tx, id)
	})
}

func change(ctx context.Context, tx *sql.Tx, id int64) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO request_changes(request_sequence) VALUES(?)", id)
	return err
}

func (s Store) Recover(ctx context.Context) error {
	return s.DB.Transaction(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, "UPDATE request_logs SET state='interrupted',finished_at=? WHERE finished_at=0", time.Now().UnixMilli())
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if count > 0 {
			if _, err := tx.ExecContext(ctx, "UPDATE request_bodies SET state='interrupted' WHERE state='pending'"); err != nil {
				return err
			}
			if err := change(ctx, tx, 0); err != nil {
				return err
			}
		}
		return Prune(ctx, tx)
	})
}

func Prune(ctx context.Context, tx *sql.Tx) error {
	aged, err := tx.ExecContext(ctx, `DELETE FROM request_logs WHERE finished_at>0 AND
		created_at < ? - (SELECT days FROM request_settings)*86400000`, time.Now().UnixMilli())
	if err != nil {
		return err
	}
	excess, err := tx.ExecContext(ctx, `DELETE FROM request_logs WHERE sequence IN (
		SELECT sequence FROM request_logs WHERE finished_at>0 ORDER BY created_at,sequence
		LIMIT (SELECT max(0,completed_count-max_entries) FROM request_settings))`)
	if err != nil {
		return err
	}
	agedCount, err := aged.RowsAffected()
	if err != nil {
		return err
	}
	excessCount, err := excess.RowsAffected()
	if err != nil {
		return err
	}
	if agedCount+excessCount > 0 {
		if err := change(ctx, tx, 0); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `UPDATE request_settings SET cursor_floor=max(cursor_floor,
	coalesce((SELECT max(cursor)-100000 FROM request_changes),0));
	DELETE FROM request_changes WHERE cursor <= (SELECT cursor_floor FROM request_settings)`)
	return err
}

func Clear(ctx context.Context, tx *sql.Tx, from, until int64) (int64, error) {
	result, err := tx.ExecContext(ctx, "DELETE FROM request_logs WHERE finished_at>0 AND created_at>=? AND created_at<?", from, until)
	if err != nil {
		return 0, err
	}
	count, err := result.RowsAffected()
	if err != nil || count == 0 {
		return count, err
	}
	return count, change(ctx, tx, 0)
}

const fields = "sequence,account_id,alias,protocol,state,status,created_at,finished_at,attempts,coalesce(usage,''),price_version,coalesce(price,''),account_name,inbound_protocol,coalesce(upstream,''),tps"

type Filter struct {
	CalendarFrom, CalendarUntil time.Time
	From, Until                 int64
	Account, Model, State       string
}

const where = `finished_at>0 AND created_at>=? AND (?=0 OR created_at<?)
	AND (?='' OR account_id=?) AND (?='' OR alias=?) AND (?='' OR state=?)`

func (f Filter) args() []any {
	return []any{f.From, f.Until, f.Until, f.Account, f.Account, f.Model, f.Model, f.State, f.State}
}

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func (s Store) Export(ctx context.Context, f Filter, write func(Entry) error) error {
	return each(ctx, s.DB, "SELECT "+fields+" FROM request_logs WHERE "+where+" ORDER BY sequence DESC", f.args(), write)
}

func each(ctx context.Context, q queryer, statement string, args []any, visit func(Entry) error) error {
	rows, err := q.QueryContext(ctx, statement, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		entry, err := scan(rows)
		if err != nil {
			return err
		}
		if err := visit(entry); err != nil {
			return err
		}
	}
	return rows.Err()
}

type scanner interface{ Scan(...any) error }

func scan(row scanner) (Entry, error) {
	var e Entry
	var attempts, usage, price, upstream string
	err := row.Scan(&e.Sequence, &e.Account, &e.Alias, &e.Protocol, &e.State, &e.Status, &e.Started, &e.Finished, &attempts, &usage, &e.PriceVersion, &price, &e.AccountName, &e.InboundProtocol, &upstream, &e.TPS)
	e.Attempts, e.Usage, e.Price = json.RawMessage(attempts), json.RawMessage(usage), json.RawMessage(price)
	if err != nil {
		return e, err
	}
	if upstream != "" {
		err = json.Unmarshal([]byte(upstream), &e.Upstream)
		return e, err
	}
	if e.State == "succeeded" {
		var prior []Attempt
		if json.Unmarshal(e.Attempts, &prior) == nil && len(prior) > 0 {
			last := prior[len(prior)-1]
			if last.Result == "succeeded" {
				e.Upstream = &Upstream{Channel: last.Channel, ChannelName: last.ChannelName, KeyID: last.KeyID, KeyName: last.KeyName, Model: last.Model, Protocol: last.Protocol}
			}
		}
	}
	return e, nil
}

type Snapshot struct {
	Running, Entries              []Entry
	Cursor, Next                  int64
	Count, Succeeded, Tokens, P95 int64
	Hours                         []Hour
	Days                          []Day
}

type Hour struct{ Start, Count, Tokens int64 }

func (s Store) Snapshot(ctx context.Context, f Filter, before int64) (out Snapshot, err error) {
	// An ordinary read transaction keeps the rows, statistics and cursor on one snapshot.
	conn, err := s.DB.Conn(ctx)
	if err != nil {
		return out, err
	}
	defer conn.Close()
	if _, err = conn.ExecContext(ctx, "BEGIN"); err != nil {
		return out, err
	}
	defer conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
	err = conn.QueryRowContext(ctx, `SELECT max(cursor_floor,coalesce((SELECT max(cursor) FROM request_changes),0)) FROM request_settings`).Scan(&out.Cursor)
	if err != nil {
		return out, err
	}
	if err = each(ctx, conn, "SELECT "+fields+" FROM request_logs WHERE finished_at=0 ORDER BY sequence DESC", nil, func(e Entry) error {
		out.Running = append(out.Running, e)
		return nil
	}); err != nil {
		return out, err
	}
	if err = each(ctx, conn, "SELECT "+fields+" FROM request_logs WHERE "+where+" AND (?=0 OR sequence<?) ORDER BY sequence DESC LIMIT 51",
		append(f.args(), before, before), func(e Entry) error {
			out.Entries = append(out.Entries, e)
			return nil
		}); err != nil {
		return out, err
	}
	if len(out.Entries) > 50 {
		out.Entries = out.Entries[:50]
		out.Next = out.Entries[49].Sequence
	}
	err = conn.QueryRowContext(ctx, `SELECT count(*),coalesce(sum(state='succeeded'),0),coalesce(sum(tokens),0) FROM request_logs WHERE `+where, f.args()...).Scan(&out.Count, &out.Succeeded, &out.Tokens)
	if err != nil {
		return out, err
	}
	if out.Count > 0 {
		offset := out.Count - (out.Count / 20) - 1
		err = conn.QueryRowContext(ctx, `SELECT max(0,finished_at-created_at) FROM request_logs WHERE `+where+` ORDER BY finished_at-created_at LIMIT 1 OFFSET ?`, append(f.args(), offset)...).Scan(&out.P95)
		if err != nil {
			return out, err
		}
	}
	if !f.CalendarFrom.IsZero() {
		out.Days, err = dailyUsage(ctx, conn, f, f.CalendarFrom, f.CalendarUntil)
		return out, err
	}
	rows, err := conn.QueryContext(ctx, `SELECT created_at/3600000*3600000,count(*),coalesce(sum(tokens),0) FROM request_logs WHERE `+where+` GROUP BY created_at/3600000 ORDER BY created_at/3600000`, f.args()...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var hour Hour
		if err := rows.Scan(&hour.Start, &hour.Count, &hour.Tokens); err != nil {
			return out, err
		}
		out.Hours = append(out.Hours, hour)
	}
	return out, rows.Err()
}

type Update struct {
	Cursor int64
	Entry  *Entry
	Reset  bool
}

func (s Store) Updates(ctx context.Context, after int64) ([]Update, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT c.cursor,c.request_sequence,s.cursor_floor FROM request_settings s
	LEFT JOIN request_changes c ON c.cursor>? ORDER BY c.cursor LIMIT 128`, after)
	if err != nil {
		return nil, err
	}
	var changes []Update
	var ids []int64
	for rows.Next() {
		var cursor, id sql.NullInt64
		var floor int64
		if err := rows.Scan(&cursor, &id, &floor); err != nil {
			rows.Close()
			return nil, err
		}
		if after < floor {
			rows.Close()
			return []Update{{Cursor: floor, Reset: true}}, nil
		}
		if cursor.Valid {
			changes = append(changes, Update{Cursor: cursor.Int64, Reset: id.Int64 == 0})
			ids = append(ids, id.Int64)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for i, id := range ids {
		if id == 0 {
			continue
		}
		e, err := scan(s.DB.QueryRowContext(ctx, "SELECT "+fields+" FROM request_logs WHERE sequence=?", id))
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return nil, err
		}
		changes[i].Entry = &e
	}
	return changes, nil
}
