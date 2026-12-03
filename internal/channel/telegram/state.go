package telegram

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"clara/internal/db/ent"
	"clara/internal/db/ent/channelbotstate"
	"clara/internal/db/ent/predicate"
	"clara/internal/db/entstore"
	"clara/internal/secret"
	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram/updates"
)

const (
	cacheRoot        = "telegram:td:cache:"
	cachePrefix      = cacheRoot + "v1:"
	configKey        = cachePrefix + "config"
	sessionKey       = cachePrefix + "session"
	peerPrefix       = cachePrefix + "peer:"
	checkpointPrefix = "telegram:td:checkpoint:v1:"
)

var (
	_ session.Storage             = (*State)(nil)
	_ updates.StateStorage        = (*State)(nil)
	_ updates.ChannelAccessHasher = (*State)(nil)
	_ updates.UserAccessHasher    = (*State)(nil)
)

// State stores the MTProto checkpoints independently of the login and peer cache.
type State struct {
	db          *entstore.Store
	key         *secret.Box
	fingerprint string
	run         context.Context
}

func NewState(db *entstore.Store, key *secret.Box, options Options) *State {
	state := &State{db: db, key: key}
	if token := strings.TrimSpace(options.BotToken); token != "" {
		digest := sha256.Sum256(fmt.Appendf(nil, "%d\n%q\n%q", options.APIID, strings.TrimSpace(options.APIHash), token))
		state.fingerprint = hex.EncodeToString(digest[:])
	}
	return state
}

// Prepare synchronizes the cache with the deployment config in the caller's startup transaction.
func (s *State) Prepare(ctx context.Context, tx *ent.Tx) error {
	ctx = entstore.WithoutDebugLogging(ctx)
	if s.fingerprint != "" {
		matches, err := s.matchesConfig(ctx, tx.ChannelBotState)
		if err != nil || matches {
			return err
		}
	}
	if _, err := tx.ChannelBotState.Delete().Where(stateIDHasPrefix(cacheRoot)).Exec(ctx); err != nil {
		return err
	}
	if s.fingerprint == "" {
		return nil
	}
	sealed, err := s.seal(configKey, s.fingerprint)
	if err != nil {
		return err
	}
	return storeValue(ctx, tx.ChannelBotState, configKey, sealed)
}

// ForRun fences storage operations to the current connection, even when gotd uses a background context.
func (s *State) ForRun(ctx context.Context) *State {
	run := *s
	run.run = ctx
	return &run
}

// Reset discards credentials tied to the previous login while preserving checkpoints.
func (s *State) Reset(ctx context.Context) error {
	return s.clearCache(ctx, channelbotstate.Or(channelbotstate.IDEQ(sessionKey), stateIDHasPrefix(peerPrefix)))
}

// ClearPeers discards hashes from a previous login while retaining the MTProto key for bot authentication.
func (s *State) ClearPeers(ctx context.Context) error {
	return s.clearCache(ctx, stateIDHasPrefix(peerPrefix))
}

func (s *State) clearCache(ctx context.Context, where predicate.ChannelBotState) error {
	return s.write(ctx, func(ctx context.Context, tx *ent.Tx) error {
		if err := s.db.LockInstallation(ctx, tx); err != nil {
			return err
		}
		matches, err := s.matchesConfig(ctx, tx.ChannelBotState)
		if err != nil || !matches {
			return err
		}
		_, err = tx.ChannelBotState.Delete().Where(where).Exec(ctx)
		return err
	})
}

func (s *State) LoadSession(ctx context.Context) ([]byte, error) {
	ctx, done := s.operation(ctx)
	defer done()
	row, err := s.db.ChannelBotState.Get(ctx, sessionKey)
	if ent.IsNotFound(err) {
		return nil, session.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	value, ok := s.open(s.cacheScope(sessionKey), row.Cursor)
	if !ok || value == "" {
		if err := s.Reset(ctx); err != nil {
			return nil, err
		}
		return nil, session.ErrNotFound
	}
	return []byte(value), nil
}

func (s *State) StoreSession(ctx context.Context, data []byte) error {
	return s.storeCache(ctx, sessionKey, string(data))
}

func (s *State) GetState(ctx context.Context, userID int64) (updates.State, bool, error) {
	ctx, done := s.operation(ctx)
	defer done()
	state, err := readCheckpoint(ctx, s.db.ChannelBotState.Query().Where(channelbotstate.IDEQ(commonKey(userID))))
	if ent.IsNotFound(err) {
		return updates.State{}, false, nil
	}
	return state, err == nil, err
}

func (s *State) SetState(ctx context.Context, userID int64, state updates.State) error {
	return s.write(ctx, func(ctx context.Context, tx *ent.Tx) error {
		return storeCheckpoint(ctx, tx.ChannelBotState, commonKey(userID), state)
	})
}

func (s *State) SetPts(ctx context.Context, userID int64, pts int) error {
	return s.updateCheckpoint(ctx, userID, func(state *updates.State) { state.Pts = pts })
}

func (s *State) SetQts(ctx context.Context, userID int64, qts int) error {
	return s.updateCheckpoint(ctx, userID, func(state *updates.State) { state.Qts = qts })
}

func (s *State) SetDate(ctx context.Context, userID int64, date int) error {
	return s.updateCheckpoint(ctx, userID, func(state *updates.State) { state.Date = date })
}

func (s *State) SetSeq(ctx context.Context, userID int64, seq int) error {
	return s.updateCheckpoint(ctx, userID, func(state *updates.State) { state.Seq = seq })
}

func (s *State) SetDateSeq(ctx context.Context, userID int64, date, seq int) error {
	return s.updateCheckpoint(ctx, userID, func(state *updates.State) {
		state.Date, state.Seq = date, seq
	})
}

func (s *State) GetChannelPts(ctx context.Context, userID, channelID int64) (int, bool, error) {
	ctx, done := s.operation(ctx)
	defer done()
	row, err := s.db.ChannelBotState.Get(ctx, channelKey(userID, channelID))
	if ent.IsNotFound(err) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	pts, err := strconv.Atoi(row.Cursor)
	return pts, err == nil, err
}

func (s *State) SetChannelPts(ctx context.Context, userID, channelID int64, pts int) error {
	return s.write(ctx, func(ctx context.Context, tx *ent.Tx) error {
		return storeValue(ctx, tx.ChannelBotState, channelKey(userID, channelID), strconv.Itoa(pts))
	})
}

func (s *State) ForEachChannels(ctx context.Context, userID int64, visit func(context.Context, int64, int) error) error {
	ctx, done := s.operation(ctx)
	defer done()
	prefix := checkpointKey(userID, "channel:")
	rows, err := s.db.ChannelBotState.Query().Where(stateIDHasPrefix(prefix)).All(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		channelID, err := strconv.ParseInt(strings.TrimPrefix(row.ID, prefix), 10, 64)
		if err != nil {
			return err
		}
		pts, err := strconv.Atoi(row.Cursor)
		if err != nil {
			return err
		}
		if err := visit(ctx, channelID, pts); err != nil {
			return err
		}
	}
	return nil
}

func (s *State) GetChannelAccessHash(ctx context.Context, userID, channelID int64) (int64, bool, error) {
	hash, _, err := s.getAccessHash(ctx, peerKey(userID, "channel", channelID))
	// Bots can use a zero hash while a peer's full data is unavailable.
	return hash, err == nil, err
}

func (s *State) SetChannelAccessHash(ctx context.Context, userID, channelID, accessHash int64) error {
	return s.setAccessHash(ctx, peerKey(userID, "channel", channelID), accessHash)
}

func (s *State) GetUserAccessHash(ctx context.Context, userID, targetUserID int64) (int64, bool, error) {
	return s.getAccessHash(ctx, peerKey(userID, "user", targetUserID))
}

func (s *State) SetUserAccessHash(ctx context.Context, userID, targetUserID, accessHash int64) error {
	return s.setAccessHash(ctx, peerKey(userID, "user", targetUserID), accessHash)
}

func (s *State) matchesConfig(ctx context.Context, bots *ent.ChannelBotStateClient) (bool, error) {
	row, err := bots.Get(ctx, configKey)
	if ent.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	value, ok := s.open(configKey, row.Cursor)
	return ok && value == s.fingerprint, nil
}

func (s *State) storeCache(ctx context.Context, id, value string) error {
	sealed, err := s.seal(s.cacheScope(id), value)
	if err != nil {
		return err
	}
	return s.write(ctx, func(ctx context.Context, tx *ent.Tx) error {
		return storeValue(ctx, tx.ChannelBotState, id, sealed)
	})
}

func (s *State) cacheScope(id string) string {
	return id + ":" + s.fingerprint
}

func (s *State) seal(scope, value string) (string, error) {
	sealed, err := s.key.SealText(scope, value)
	if err != nil {
		return "", err
	}
	return base64.RawStdEncoding.EncodeToString(sealed), nil
}

func (s *State) open(scope, value string) (string, bool) {
	sealed, err := base64.RawStdEncoding.DecodeString(value)
	if err != nil {
		return "", false
	}
	plaintext, err := s.key.OpenText(scope, sealed)
	return plaintext, err == nil
}

func (s *State) getAccessHash(ctx context.Context, key string) (int64, bool, error) {
	ctx, done := s.operation(ctx)
	defer done()
	row, err := s.db.ChannelBotState.Get(ctx, key)
	if ent.IsNotFound(err) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	value, ok := s.open(s.cacheScope(key), row.Cursor)
	if !ok {
		return 0, false, nil
	}
	hash, err := strconv.ParseInt(value, 10, 64)
	return hash, err == nil, err
}

func (s *State) setAccessHash(ctx context.Context, key string, hash int64) error {
	if hash == 0 {
		return nil
	}
	current, found, err := s.getAccessHash(ctx, key)
	if err != nil || found && current == hash {
		return err
	}
	return s.storeCache(ctx, key, strconv.FormatInt(hash, 10))
}

func (s *State) updateCheckpoint(ctx context.Context, userID int64, update func(*updates.State)) error {
	return s.write(ctx, func(ctx context.Context, tx *ent.Tx) error {
		id := commonKey(userID)
		query := tx.ChannelBotState.Query().Where(channelbotstate.IDEQ(id))
		if s.db.Dialect() == dialect.Postgres {
			query.ForUpdate()
		}
		state, err := readCheckpoint(ctx, query)
		if err != nil {
			return err
		}
		update(&state)
		return storeCheckpoint(ctx, tx.ChannelBotState, id, state)
	})
}

func readCheckpoint(ctx context.Context, query *ent.ChannelBotStateQuery) (updates.State, error) {
	var state updates.State
	row, err := query.Only(ctx)
	if err != nil {
		return state, err
	}
	err = json.Unmarshal([]byte(row.Cursor), &state)
	return state, err
}

func storeCheckpoint(ctx context.Context, bots *ent.ChannelBotStateClient, id string, state updates.State) error {
	encoded, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return storeValue(ctx, bots, id, string(encoded))
}

func storeValue(ctx context.Context, bots *ent.ChannelBotStateClient, id, value string) error {
	return bots.Create().SetID(id).SetCursor(value).OnConflictColumns(channelbotstate.FieldID).UpdateCursor().Exec(ctx)
}

func (s *State) operation(ctx context.Context) (context.Context, func()) {
	ctx = entstore.WithoutDebugLogging(ctx)
	if s.run == nil {
		return ctx, func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	if s.run.Err() != nil {
		cancel()
		return ctx, cancel
	}
	stop := context.AfterFunc(s.run, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

func (s *State) write(ctx context.Context, apply func(context.Context, *ent.Tx) error) error {
	ctx, done := s.operation(ctx)
	defer done()
	return s.db.Write(ctx, func(tx *ent.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := apply(ctx, tx); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if s.run != nil {
			return s.run.Err()
		}
		return nil
	})
}

func stateIDHasPrefix(prefix string) predicate.ChannelBotState {
	return predicate.ChannelBotState(entsql.FieldHasPrefix(channelbotstate.FieldID, prefix))
}

func checkpointKey(userID int64, scope string) string {
	return checkpointPrefix + strconv.FormatInt(userID, 10) + ":" + scope
}

func commonKey(userID int64) string {
	return checkpointKey(userID, "common")
}

func channelKey(userID, channelID int64) string {
	return checkpointKey(userID, "channel:"+strconv.FormatInt(channelID, 10))
}

func peerKey(userID int64, kind string, id int64) string {
	return fmt.Sprintf("%s%d:%s:%d", peerPrefix, userID, kind, id)
}
