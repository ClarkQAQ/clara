package host

import (
	"context"

	ent "clara/ent/cloud"
	"clara/internal/selected/billing/cloud"
)

func RequirePersonalAgent(ctx context.Context, client *ent.Client, account string) error {
	rights, err := billing.ResolveRights(ctx, client, account, Now())
	if err != nil {
		return err
	}
	if !rights.PersonalAgent {
		return ErrPersonalAgent
	}
	return nil
}
