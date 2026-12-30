package toolchannel

import (
	"context"
	"strings"

	ent "clara/ent/cloud"
	row "clara/ent/cloud/toolchannel"
	"clara/internal/secret"
)

type Backup struct {
	Channel Channel `json:"channel"`
	Key     string  `json:"key,omitempty"`
}

type ImportPlan struct {
	Existing                  map[string]int64
	Pending                   map[string]string
	Created, Updated, Skipped int
	writes                    []Backup
}

func (s *Service) Export(ctx context.Context, tx *ent.Tx) ([]Backup, error) {
	rows, err := tx.ToolChannel.Query().Order(ent.Asc(row.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Backup, 0, len(rows))
	for _, r := range rows {
		c, err := decode(r)
		if err != nil {
			return nil, err
		}
		if err := s.open(&c, r); err != nil {
			return nil, err
		}
		out = append(out, Backup{Channel: c, Key: c.Secret})
	}
	return out, nil
}

func PlanImport(ctx context.Context, tx *ent.Tx, input []Backup, overwrite bool) (ImportPlan, error) {
	plan := ImportPlan{Existing: map[string]int64{}, Pending: map[string]string{}}
	for _, item := range input {
		c := &item.Channel
		if strings.TrimSpace(c.ID) == "" || plan.Pending[c.ID] != "" {
			return plan, ErrInvalid
		}
		item.Key = strings.TrimSpace(item.Key)
		c.HasSecret = item.Key != ""
		if c.Kind == MCP {
			if _, err := mcpHeaders(item.Key); err != nil {
				return plan, err
			}
		} else if c.HasSecret && c.Provider != "deepseek" && c.Kind != Image {
			return plan, ErrInvalid
		}
		if err := c.normalize(); err != nil {
			return plan, err
		}
		plan.Pending[c.ID] = c.Kind
		r, err := tx.ToolChannel.Get(ctx, c.ID)
		switch {
		case ent.IsNotFound(err):
			c.Revision = 1
			plan.Created++
		case err != nil:
			return plan, err
		default:
			old, err := decode(r)
			if err != nil {
				return plan, err
			}
			if old.Kind != c.Kind || old.Provider != c.Provider {
				return plan, ErrInvalid
			}
			plan.Existing[c.ID] = r.Revision
			if !overwrite {
				plan.Skipped++
				continue
			}
			c.Revision = r.Revision + 1
			plan.Updated++
		}
		plan.writes = append(plan.writes, item)
	}
	return plan, nil
}

func (p ImportPlan) Apply(ctx context.Context, tx *ent.Tx, box *secret.Box) error {
	for _, item := range p.writes {
		var credentials []byte
		if item.Key != "" {
			var err error
			credentials, err = box.SealText("tool-channel:"+item.Channel.ID, item.Key)
			if err != nil {
				return err
			}
		}
		if err := save(ctx, tx, item.Channel, credentials); err != nil {
			return err
		}
	}
	return nil
}
