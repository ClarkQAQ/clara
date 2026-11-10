package server

import (
	"context"
	"encoding/json"
	"strings"

	v1 "clara-cloud/internal/rpc/clara/v1"
)

func (s *Server) accountLabels(ctx context.Context, ids []string) (map[string]string, error) {
	result := map[string]string{}
	if len(ids) == 0 {
		return result, nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.Auth.DB.QueryContext(ctx, `SELECT id,coalesce(nullif(display_name,''),email)
	FROM accounts WHERE id IN (SELECT value FROM json_each(?))`, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, label string
		if err := rows.Scan(&id, &label); err != nil {
			return nil, err
		}
		result[id] = label
	}
	return result, rows.Err()
}

func accountReference(labels map[string]string, id, snapshot string) *v1.AccountReference {
	if id == "" {
		return nil
	}
	if label, ok := labels[id]; ok {
		return &v1.AccountReference{Id: id, Label: label}
	}
	if snapshot == "" {
		snapshot = "已删除账号"
	}
	return &v1.AccountReference{Id: id, Label: snapshot, Deleted: true}
}

func auditAccount(labels map[string]string, id, snapshot string) *v1.AccountReference {
	if _, ok := labels[id]; ok || snapshot != "" || strings.HasPrefix(id, "account_") {
		return accountReference(labels, id, snapshot)
	}
	return nil
}
