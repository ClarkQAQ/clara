package code

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	ent "clara/ent/code"
	"clara/ent/code/session"
	"clara/ent/code/sessiondelivery"
	"clara/pkg/util/errs"
)

// A delivery is committed before attempting to wake the target. Repeating the
// same request only reads its receipt, even after the target releases its lock.
type Delivery struct {
	db *ent.Client
	id int
}

func (d *Delivery) Close() error { return d.db.Close() }

func PostSession(ctx context.Context, home, source, target, request, operation string, body []byte) (*Delivery, error) {
	db, err := openDatabase(ctx, home, false)
	if err != nil {
		return nil, err
	}
	d := &Delivery{db: db}
	err = transact(ctx, db, func(tx *ent.Tx) error {
		previous, err := tx.SessionDelivery.Query().Where(sessiondelivery.RequestIDEQ(request)).Only(ctx)
		if err == nil {
			if previous.Target != target || previous.Source != source || previous.Operation != operation || !bytes.Equal(previous.Input, body) {
				return errs.ErrConflict
			}
			d.id = previous.ID
			return nil
		}
		if !ent.IsNotFound(err) {
			return err
		}
		if _, err = tx.Session.Query().Where(session.IDEQ(target)).OnlyID(ctx); err != nil {
			return err
		}
		item, err := tx.SessionDelivery.Create().SetSource(source).SetTarget(target).SetOperation(operation).SetInput(body).SetRequestID(request).Save(ctx)
		if err == nil {
			d.id = item.ID
		}
		return err
	})
	if err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return d, nil
}

func (d *Delivery) Receipt(ctx context.Context) (json.RawMessage, bool, error) {
	item, err := d.db.SessionDelivery.Query().Where(sessiondelivery.IDEQ(d.id)).Select(sessiondelivery.FieldState, sessiondelivery.FieldError, sessiondelivery.FieldOutput).Only(ctx)
	if err != nil {
		return nil, false, err
	}
	if item.Error != "" {
		return nil, true, errors.New(item.Error)
	}
	return item.Output, item.State == sessiondelivery.StateDone, nil
}

// ClaimSessionRequest is called serially by the session lock holder only.
// Previously claimed work has an uncertain outcome and must not be replayed.
func (s *Store) ClaimSessionRequest(ctx context.Context) (*ent.SessionDelivery, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil || s.lock == nil {
		return nil, nil
	}
	target := s.data.Meta.ID
	for {
		d, err := s.db.SessionDelivery.Query().Where(sessiondelivery.TargetEQ(target), sessiondelivery.StateIn(sessiondelivery.StatePending, sessiondelivery.StateClaimed)).Order(sessiondelivery.ByID()).First(ctx)
		if ent.IsNotFound(err) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if d.State == sessiondelivery.StatePending {
			return s.db.SessionDelivery.UpdateOneID(d.ID).SetState(sessiondelivery.StateClaimed).Save(ctx)
		}
		err = s.db.SessionDelivery.UpdateOneID(d.ID).SetState(sessiondelivery.StateDone).SetError("Previous session process interrupted delivery. Check the target history before retrying.").Exec(ctx)
		if err != nil {
			return nil, err
		}
	}
}

func (s *Store) CompleteSessionRequest(ctx context.Context, id int, result any, failure error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	out, err := json.Marshal(result)
	if err != nil {
		failure = err
	}
	set := s.db.SessionDelivery.UpdateOneID(id).SetState(sessiondelivery.StateDone).SetOutput(out)
	if failure != nil {
		set.SetError(failure.Error())
	}
	return set.Exec(ctx)
}
