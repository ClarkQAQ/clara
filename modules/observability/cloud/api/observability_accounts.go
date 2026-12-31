package observabilityapi

import (
	"context"
	"strings"

	"clara/ent/cloud/account"
	v1 "clara/internal/rpc/cloud/v1"
	"clara/internal/selected/account/cloud/profiles"
)

func (s ObservabilityAPI) AccountLabels(ctx context.Context, ids []string) (map[string]string, error) {
	result := map[string]string{}
	if len(ids) == 0 {
		return result, nil
	}
	rows, err := s.Auth.DB.Account.Query().Where(account.IDIn(ids...)).
		Select(account.FieldID, account.FieldDisplayName, account.FieldEmail, account.FieldNostrPubkey).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		result[row.ID] = profiles.EffectiveDisplayName(row)
	}
	return result, nil
}

func AccountReference(labels map[string]string, id, snapshot string) *v1.AccountReference {
	if id == "" {
		return nil
	}
	if label, ok := labels[id]; ok {
		return &v1.AccountReference{Id: id, Label: label}
	}
	if snapshot == "" {
		return &v1.AccountReference{Id: id, Label: "Deleted account", Deleted: true, LabelIsPlaceholder: true}
	}
	return &v1.AccountReference{Id: id, Label: snapshot, Deleted: true}
}

func auditAccount(labels map[string]string, id, snapshot string) *v1.AccountReference {
	if _, ok := labels[id]; ok || snapshot != "" || strings.HasPrefix(id, "account_") {
		return AccountReference(labels, id, snapshot)
	}
	return nil
}
