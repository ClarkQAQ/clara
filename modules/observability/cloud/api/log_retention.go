package observabilityapi

import (
	"context"
	"math"
	"time"

	ent "clara/ent/cloud"
	"clara/ent/cloud/auditentry"
	"clara/internal/selected/chat/cloud/host"
	requestlog "clara/internal/selected/observability/cloud"
)

type LogRetention struct {
	RequestDays    int32 `json:"request_days"`
	RequestCount   int32 `json:"request_count"`
	AuditDays      int32 `json:"audit_days"`
	RecordBodies   bool  `json:"record_bodies"`
	BodyLimitBytes int64 `json:"body_limit_bytes"`
}

func (value LogRetention) Valid() bool {
	return value.RequestDays >= 1 && value.RequestDays <= 3650 &&
		value.RequestCount >= 1 && value.RequestCount <= 1000000 &&
		value.AuditDays >= 1 && value.AuditDays <= 3650 &&
		value.BodyLimitBytes >= 1 && value.BodyLimitBytes <= math.MaxInt32
}

func (s ObservabilityAPI) ReadLogRetention(ctx context.Context, tx *ent.Tx, lock bool) (LogRetention, error) {
	var request *ent.RequestSetting
	var audit *ent.AuditSetting
	var err error
	if lock {
		request, err = s.Auth.DB.LockRequestSettings(ctx, tx)
		if err == nil {
			audit, err = s.Auth.DB.LockAuditSettings(ctx, tx)
		}
	} else {
		request, err = tx.RequestSetting.Get(ctx, 1)
		if err == nil {
			audit, err = tx.AuditSetting.Get(ctx, 1)
		}
	}
	if err != nil {
		return LogRetention{}, err
	}
	return LogRetention{
		RequestDays: int32(request.Days), RequestCount: int32(request.MaxEntries), AuditDays: int32(audit.Days),
		RecordBodies: request.RecordBodies, BodyLimitBytes: request.BodyLimitBytes,
	}, nil
}

func (s ObservabilityAPI) WriteLogRetention(ctx context.Context, tx *ent.Tx, before, after LogRetention) error {
	if !after.Valid() {
		return host.ErrInvalid
	}
	if before == after {
		return nil
	}
	if err := tx.RequestSetting.UpdateOneID(1).SetDays(int64(after.RequestDays)).SetMaxEntries(int64(after.RequestCount)).
		SetRecordBodies(after.RecordBodies).SetBodyLimitBytes(after.BodyLimitBytes).Exec(ctx); err != nil {
		return err
	}
	if before.RequestDays != after.RequestDays || before.RequestCount != after.RequestCount {
		if err := requestlog.New(s.Auth.DB).Prune(ctx, tx); err != nil {
			return err
		}
	}
	if before.AuditDays != after.AuditDays {
		if err := tx.AuditSetting.UpdateOneID(1).SetDays(int64(after.AuditDays)).Exec(ctx); err != nil {
			return err
		}
		cutoff := time.Now().Add(-time.Duration(after.AuditDays) * 24 * time.Hour).UnixMilli()
		_, err := tx.AuditEntry.Delete().Where(auditentry.CreatedAtLT(cutoff)).Exec(ctx)
		return err
	}
	return nil
}
