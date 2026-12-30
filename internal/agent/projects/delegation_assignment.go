package projects

import (
	"context"

	ent "clara/ent/cloud"
	"clara/ent/cloud/delegation"
	report "clara/ent/cloud/delegationreport"
)

func expireMovedReports(ctx context.Context, tx *ent.Tx, target string) error {
	return tx.DelegationReport.Update().Where(report.HasDispatchWith(delegation.TargetIDEQ(target), delegation.AssignmentNotNil()), report.StateIn("pending", "passed", "needs_work", "recorded")).SetState("expired").Exec(ctx)
}
