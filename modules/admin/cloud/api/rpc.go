package adminapi

import (
	"context"

	ent "clara/ent/cloud"
	blobentity "clara/ent/cloud/blob"
	"clara/ent/cloud/run"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/selected/cloud/cloud/endpoint"
	"connectrpc.com/connect"
)

func (s AdminAPI) GetDiagnostics(ctx context.Context, req *connect.Request[v1.GetDiagnosticsRequest]) (*connect.Response[v1.GetDiagnosticsResponse], error) {
	if _, err := s.Admin(ctx, req.Header()); err != nil {
		return nil, err
	}
	msg := &v1.GetDiagnosticsResponse{}
	err := s.Auth.DB.Read(ctx, func(tx *ent.Tx) error {
		accounts, err := tx.Account.Query().Count(ctx)
		if err != nil {
			return err
		}
		msg.Accounts = int64(accounts)
		var states []struct {
			State run.State
			Count int64
		}
		err = tx.Run.Query().Where(run.StateIn(run.StateQueued, run.StateRunning, run.StateStopping)).
			GroupBy(run.FieldState).Aggregate(ent.Count()).Scan(ctx, &states)
		if err != nil {
			return err
		}
		for _, row := range states {
			switch row.State {
			case run.StateQueued:
				msg.Queued = row.Count
			case run.StateRunning, run.StateStopping:
				msg.Running += row.Count
			}
		}
		var totals []struct {
			Count int64
			Sum   *int64
		}
		if err := tx.Blob.Query().Aggregate(ent.Count(), ent.Sum(blobentity.FieldSize)).Scan(ctx, &totals); err != nil {
			return err
		}
		msg.Blobs = totals[0].Count
		if totals[0].Sum != nil {
			msg.BlobBytes = *totals[0].Sum
		}
		return nil
	})
	return endpoint.Response(msg, s.RPCError(ctx, err))
}
