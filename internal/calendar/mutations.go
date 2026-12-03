package calendar

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"reflect"
	"strings"

	"clara/internal/db/ent"
	accountentity "clara/internal/db/ent/account"
	"clara/internal/db/ent/calendarentry"
	"clara/internal/db/ent/calendaroperation"
	"clara/internal/db/entstore"
	"clara/internal/id"
)

type action string

const (
	createEntry  action = "create"
	updateEntry  action = "update"
	deleteEntry  action = "delete"
	completeTask action = "set_completed"
)

type mutationRequest struct {
	Action    action
	ID        string
	Version   int64
	Data      EntryData
	Completed bool
}

func (s *Service) Create(ctx context.Context, account, operationID string, data EntryData) (Mutation, error) {
	return s.mutate(ctx, account, operationID, mutationRequest{Action: createEntry, Data: data})
}

func (s *Service) Update(ctx context.Context, account, operationID, id string, version int64, data EntryData) (Mutation, error) {
	return s.mutate(ctx, account, operationID, mutationRequest{Action: updateEntry, ID: id, Version: version, Data: data})
}

func (s *Service) Delete(ctx context.Context, account, operationID, id string, version int64) (Mutation, error) {
	return s.mutate(ctx, account, operationID, mutationRequest{Action: deleteEntry, ID: id, Version: version})
}

func (s *Service) SetCompleted(ctx context.Context, account, operationID, id string, version int64, completed bool) (Mutation, error) {
	return s.mutate(ctx, account, operationID, mutationRequest{Action: completeTask, ID: id, Version: version, Completed: completed})
}

func (s *Service) RecoverMutation(ctx context.Context, account, operationID string) (Mutation, error) {
	return s.RecoverMutationWithClient(ctx, s.db.Client, account, operationID)
}

// RecoverMutationWithClient can read a receipt within the Agent's checkpoint transaction.
func (s *Service) RecoverMutationWithClient(ctx context.Context, client *ent.Client, account, operationID string) (Mutation, error) {
	if !validToken(operationID) {
		return Mutation{}, invalid("calendar_operation_id_invalid", "Invalid calendar operation ID")
	}
	ctx = entstore.WithoutDebugLogging(ctx)
	row, err := client.CalendarOperation.Query().Where(calendaroperation.AccountIDEQ(account),
		calendaroperation.OperationIDEQ(operationID), calendaroperation.HasAccountWith(accountentity.DisabledEQ(false))).Only(ctx)
	if ent.IsNotFound(err) {
		return Mutation{}, ErrNotFound
	}
	if err != nil {
		return Mutation{}, err
	}
	return Mutation{ID: row.EntryID, Version: row.EntryVersion}, nil
}

func (s *Service) mutate(ctx context.Context, account, operationID string, request mutationRequest) (Mutation, error) {
	if !validToken(operationID) {
		return Mutation{}, invalid("calendar_operation_id_invalid", "Invalid calendar operation ID")
	}
	if request.Action != createEntry && (!validToken(request.ID) || request.Version < 1) {
		return Mutation{}, invalid("calendar_entry_revision_invalid", "Invalid calendar entry ID or revision")
	}
	legacyLocation := strings.TrimSpace(request.Data.Location)
	if request.Action == createEntry || request.Action == updateEntry {
		data, err := normalizeEntry(request.Data)
		if err != nil {
			return Mutation{}, err
		}
		request.Data = data
	}
	fingerprint, legacyFingerprint, err := mutationFingerprints(request, legacyLocation)
	if err != nil {
		return Mutation{}, err
	}
	ctx = entstore.WithoutDebugLogging(ctx)
	var result Mutation
	err = s.db.Write(ctx, func(tx *ent.Tx) error {
		if err := s.lockAccount(ctx, tx, account); err != nil {
			return err
		}
		receipt, err := tx.CalendarOperation.Query().Where(calendaroperation.AccountIDEQ(account),
			calendaroperation.OperationIDEQ(operationID)).Only(ctx)
		if err == nil {
			if !bytes.Equal(receipt.RequestHash, fingerprint) && !bytes.Equal(receipt.RequestHash, legacyFingerprint) {
				return ErrConflict
			}
			result = Mutation{ID: receipt.EntryID, Version: receipt.EntryVersion}
			return nil
		}
		if !ent.IsNotFound(err) {
			return err
		}
		result, err = s.applyMutation(ctx, tx, account, request)
		if err != nil {
			return err
		}
		return tx.CalendarOperation.Create().SetAccountID(account).SetOperationID(operationID).
			SetRequestHash(fingerprint).SetEntryID(result.ID).SetEntryVersion(result.Version).Exec(ctx)
	})
	if err != nil {
		return Mutation{}, err
	}
	return result, nil
}

func mutationFingerprints(request mutationRequest, legacyLocation string) (current, legacy []byte, err error) {
	current, err = mutationFingerprint(request)
	if err != nil || legacyLocation == "" || request.Data.Kind != KindEvent || !validLine(legacyLocation, 400) {
		return current, nil, err
	}
	request.Data.Location = legacyLocation
	legacy, err = mutationFingerprint(request)
	return current, legacy, err
}

func mutationFingerprint(request mutationRequest) ([]byte, error) {
	body, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(body)
	return digest[:], nil
}

func (s *Service) applyMutation(ctx context.Context, tx *ent.Tx, account string, request mutationRequest) (Mutation, error) {
	now := s.now().UnixMilli()
	if request.Action == createEntry {
		create := tx.CalendarEntry.Create().SetID(id.New("calendar_entry")).SetAccountID(account).SetKind(calendarentry.Kind(request.Data.Kind)).
			SetCreatedAt(now).SetUpdatedAt(now)
		applyEntryData(create.Mutation(), request.Data)
		row, err := create.Save(ctx)
		if err != nil {
			return Mutation{}, err
		}
		entstore.MarkChangeAfterCommit(ctx, tx)
		return Mutation{ID: row.ID, Version: row.Version}, nil
	}
	row, err := tx.CalendarEntry.Query().Where(calendarentry.AccountIDEQ(account), calendarentry.IDEQ(request.ID)).Only(ctx)
	if ent.IsNotFound(err) {
		return Mutation{}, ErrNotFound
	}
	if err != nil {
		return Mutation{}, err
	}
	if row.Version != request.Version {
		return Mutation{}, ErrConflict
	}
	result := Mutation{ID: row.ID, Version: row.Version + 1}
	ownerAndVersion := calendarentry.And(calendarentry.AccountIDEQ(account), calendarentry.VersionEQ(row.Version))
	if request.Action == deleteEntry {
		err := tx.CalendarEntry.DeleteOneID(row.ID).Where(ownerAndVersion).Exec(ctx)
		if err == nil {
			entstore.MarkChangeAfterCommit(ctx, tx)
		}
		return result, versionedWriteError(err)
	}
	update := tx.CalendarEntry.UpdateOneID(row.ID).Where(ownerAndVersion).AddVersion(1).SetUpdatedAt(now)
	changed := true
	switch request.Action {
	case updateEntry:
		if Kind(row.Kind) != request.Data.Kind {
			return Mutation{}, invalid("calendar_kind_changed", "The entry type must match the original entry")
		}
		changed = !reflect.DeepEqual(calendarEntry(row).Data, request.Data)
		applyEntryData(update.Mutation(), request.Data)
	case completeTask:
		if row.Kind != calendarentry.KindTask {
			return Mutation{}, invalid("calendar_task_completion_required", "Only tasks can be marked complete")
		}
		if (row.CompletedAt != nil) == request.Completed {
			return Mutation{ID: row.ID, Version: row.Version}, nil
		}
		if request.Completed {
			update.SetCompletedAt(now)
		} else {
			update.ClearCompletedAt()
		}
	}
	if err := update.Exec(ctx); err != nil {
		return result, versionedWriteError(err)
	}
	if changed {
		entstore.MarkChangeAfterCommit(ctx, tx)
	}
	return result, nil
}

func versionedWriteError(err error) error {
	if ent.IsNotFound(err) {
		return ErrConflict
	}
	return err
}
