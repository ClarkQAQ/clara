package conversation

import (
	"context"

	ent "clara/ent/cloud"
	"clara/ent/cloud/delegation"
	report "clara/ent/cloud/delegationreport"
	"clara/ent/cloud/residentagent"
	"clara/ent/cloud/residentevent"
)

func clearDelegationReviews(ctx context.Context, tx *ent.Tx, owner string) error {
	if _, err := tx.DelegationReport.Delete().Where(report.HasDispatchWith(delegation.SourceAgentIDEQ(owner))).Exec(ctx); err != nil {
		return err
	}
	if err := tx.Delegation.Update().Where(delegation.SourceAgentIDEQ(owner), delegation.StatusNEQ("pending")).ClearAssignment().Exec(ctx); err != nil {
		return err
	}
	return tx.ResidentEvent.Update().Where(residentevent.HasAgentWith(residentagent.ConversationIDEQ(owner)),
		residentevent.KindIn("delegation", "delegation_review"), residentevent.DeliveredEQ(true)).SetBody("").Exec(ctx)
}
