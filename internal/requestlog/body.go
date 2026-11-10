package requestlog

import (
	"context"
	"database/sql"
	"errors"
)

const DefaultBodyLimit = 2 << 20

type Body struct {
	State  string `json:"state"`
	Format string `json:"format,omitempty"`
	Data   []byte `json:"data,omitempty"`
}

type Capture struct {
	limit int
	body  Body
}

func NewCapture(enabled bool, limit int) *Capture {
	state := "disabled"
	if enabled {
		state = "saved"
	}
	return &Capture{limit: limit, body: Body{State: state}}
}

func (c *Capture) Append(data []byte) {
	if c.body.State != "saved" {
		return
	}
	if len(data) > c.limit-len(c.body.Data) {
		c.body.Data = nil
		c.body.State = "too_large"
		return
	}
	c.body.Data = append(c.body.Data, data...)
}

func (c *Capture) Body(format string) Body {
	body := c.body
	body.Format = format
	return body
}

func saveBody(ctx context.Context, tx *sql.Tx, sequence int64, direction string, body Body) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO request_bodies(sequence,direction,state,format,body) VALUES(?,?,?,?,?)
	ON CONFLICT(sequence,direction) DO UPDATE SET state=excluded.state,format=excluded.format,body=excluded.body`,
		sequence, direction, body.State, body.Format, body.Data)
	return err
}

func (s Store) Body(ctx context.Context, sequence int64, direction string) (Body, error) {
	var out Body
	err := s.DB.QueryRowContext(ctx, `SELECT coalesce(b.state,'unavailable'),coalesce(b.format,''),b.body FROM request_logs r
	LEFT JOIN request_bodies b ON b.sequence=r.sequence AND b.direction=? WHERE r.sequence=?`, direction, sequence).Scan(&out.State, &out.Format, &out.Data)
	return out, err
}

func (s Store) Download(ctx context.Context, f Filter, includeBodies bool, write func(Entry, Body, Body) error) error {
	var ceiling int64
	if err := s.DB.QueryRowContext(ctx, "SELECT coalesce(max(sequence),0) FROM request_logs").Scan(&ceiling); err != nil {
		return err
	}
	for ceiling > 0 {
		var page []Entry
		err := each(ctx, s.DB, "SELECT "+fields+" FROM request_logs WHERE "+where+" AND sequence<=? ORDER BY sequence DESC LIMIT 32",
			append(f.args(), ceiling), func(entry Entry) error { page = append(page, entry); return nil })
		if err != nil {
			return err
		}
		if len(page) == 0 {
			return nil
		}
		for _, entry := range page {
			if !includeBodies {
				if err := write(entry, Body{}, Body{}); err != nil {
					return err
				}
				continue
			}
			input, err := s.Body(ctx, entry.Sequence, "input")
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			output, err := s.Body(ctx, entry.Sequence, "output")
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			if err := write(entry, input, output); err != nil {
				return err
			}
		}
		ceiling = page[len(page)-1].Sequence - 1
	}
	return nil
}
