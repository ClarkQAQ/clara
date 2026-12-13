package entstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"entgo.io/ent/dialect"
)

// Keep all old duration and amount fields verbatim. Earlier tiers always had
// access to the personal Agent and used the installation's storage limit.
func migrateBillingCatalog(ctx context.Context, tx *sql.Tx, columnExists, backend string) error {
	var storage, billing bool
	if err := tx.QueryRowContext(ctx, columnExists, "runtime_settings", "quota_storage_bytes").Scan(&storage); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, columnExists, "runtime_settings", "billing").Scan(&billing); err != nil {
		return err
	}
	if !storage && !billing {
		return nil
	}
	quota, tiers := "268435456", "'{}'"
	if storage {
		quota = "quota_storage_bytes"
	}
	if billing {
		tiers = "COALESCE(CAST(billing AS TEXT),'{}')"
	}
	var limit int64
	var raw string
	err := tx.QueryRowContext(ctx, "SELECT "+quota+", "+tiers+" FROM runtime_settings WHERE singleton = 1").Scan(&limit, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var catalog struct {
		Base          json.RawMessage              `json:"base"`
		Tiers         []map[string]json.RawMessage `json:"tiers"`
		DefaultTierID string                       `json:"default_tier_id,omitempty"`
	}
	if err := json.Unmarshal([]byte(raw), &catalog); err != nil {
		return err
	}
	catalog.Base = json.RawMessage(fmt.Sprintf(`{"personal_agent":true,"storage_bytes":%d}`, limit))
	for _, tier := range catalog.Tiers {
		if tier == nil {
			return errors.New("invalid legacy subscription tier")
		}
		tier["inherit_storage"] = json.RawMessage("true")
		tier["rights"] = json.RawMessage(`{"personal_agent":true,"storage_bytes":0}`)
	}
	encoded, err := json.Marshal(catalog)
	if err != nil {
		return err
	}
	value := "?"
	if backend == dialect.Postgres {
		value = "$1"
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO billing_catalog (id,revision,settings) VALUES (1,0,"+value+") ON CONFLICT (id) DO NOTHING", string(encoded))
	return err
}
