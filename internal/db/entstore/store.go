package entstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"clara/internal/db/ent"
	"clara/internal/db/ent/auditsetting"
	"clara/internal/db/ent/installation"
	"clara/internal/db/ent/requestsetting"
	_ "clara/internal/db/ent/runtime"
	"clara/internal/db/ent/storagegrant"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/schema"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

const SQLiteFilename = "db.sqlite3"

const (
	installationID       = "clara"
	serverLockKey  int64 = 0x436c617261436c64
)

var ErrDatabaseInUse = errors.New("another workspace server owns this PostgreSQL database")

type Config struct {
	DataRoot    string
	DatabaseURL string
}

type Store struct {
	*ent.Client
	dialect      string
	accounts     accountCaches
	watches      eventWatches
	serverLock   *sql.Conn
	sqliteWrites chan struct{}
	closeOnce    sync.Once
	closeErr     error
}

func Open(ctx context.Context, cfg Config) (*Store, error) {
	return open(ctx, cfg, false, false)
}

func Initialize(ctx context.Context, cfg Config) (*Store, error) {
	return open(ctx, cfg, true, false)
}

func InitializeServer(ctx context.Context, cfg Config) (*Store, error) {
	return open(ctx, cfg, true, true)
}

func open(ctx context.Context, cfg Config, initialize, server bool) (*Store, error) {
	if cfg.DataRoot == "" {
		return nil, errors.New("DATA_ROOT is required")
	}
	root, err := filepath.Abs(cfg.DataRoot)
	if err != nil {
		return nil, err
	}
	if err := rejectLegacy(root); err != nil {
		return nil, err
	}
	backend, pool, err := connect(root, cfg.DatabaseURL, initialize)
	if err != nil {
		return nil, err
	}
	sqlDriver := entsql.OpenDB(backend, pool)
	var driver dialect.Driver = sqlDriver
	logger := slog.Default()
	if logger.Enabled(ctx, slog.LevelDebug) {
		driver = &debugDriver{
			debugStatements: debugStatements{ExecQuerier: sqlDriver, logger: logger.With("component", "ent"), name: "driver"},
			driver:          sqlDriver,
		}
	}
	store := &Store{Client: ent.NewClient(ent.Driver(driver)), dialect: backend}
	store.initAccountCaches()
	if backend == dialect.SQLite {
		store.sqliteWrites = make(chan struct{}, 1)
	}
	ready := false
	defer func() {
		if !ready {
			_ = store.Close()
		}
	}()
	if err := pool.PingContext(ctx); err != nil {
		if backend == dialect.Postgres {
			return nil, errors.New("could not connect to the configured PostgreSQL database; check DATABASE_URL and database permissions")
		}
		return nil, fmt.Errorf("open SQLite: %w", err)
	}
	if server && backend == dialect.Postgres {
		if err := store.lockPostgres(ctx, pool); err != nil {
			return nil, err
		}
	}
	if backend == dialect.SQLite {
		var mode string
		query := "PRAGMA journal_mode"
		if initialize {
			query += "=WAL"
		}
		if err := pool.QueryRowContext(ctx, query).Scan(&mode); err != nil {
			return nil, fmt.Errorf("check SQLite WAL: %w", err)
		}
		if mode != "wal" {
			return nil, fmt.Errorf("expected SQLite WAL mode, got %q", mode)
		}
	}
	if initialize {
		var options []schema.MigrateOption
		if backend == dialect.SQLite {
			options = append(options, schema.WithApplyHook(preserveSQLiteFileSequences))
		}
		if err := store.Client.Schema.Create(ctx, options...); err != nil {
			return nil, fmt.Errorf("initialize Ent schema: %w", err)
		}
		if err := migrateLegacyColumns(ctx, pool, backend); err != nil {
			return nil, fmt.Errorf("migrate legacy columns: %w", err)
		}
		if err := backfillAgentTickBaseline(ctx, pool); err != nil {
			return nil, fmt.Errorf("initialize Agent heartbeat baseline: %w", err)
		}
		if _, err := store.StorageGrant.Delete().Where(storagegrant.JoinedAtEQ(0)).Exec(ctx); err != nil {
			return nil, fmt.Errorf("remove pending email invitations: %w", err)
		}
		if err := store.seed(ctx); err != nil {
			return nil, fmt.Errorf("initialize database defaults: %w", err)
		}
		if err := store.migrateFilePublicIDs(ctx); err != nil {
			return nil, fmt.Errorf("migrate file public IDs: %w", err)
		}
	} else if initialized, err := store.Installation.Query().Where(installation.IDEQ(installationID)).Exist(ctx); err != nil || !initialized {
		return nil, errors.New("database not initialized; start the workspace server with this database configuration first")
	}
	ready = true
	return store, nil
}

func backfillAgentTickBaseline(ctx context.Context, pool *sql.DB) error {
	_, err := pool.ExecContext(ctx, `UPDATE resident_agents
		SET tick_last_finished_at = (
			SELECT finished_at FROM agent_tick_runs
			WHERE agent_id = resident_agents.id AND finished_at > 0
			ORDER BY sequence DESC LIMIT 1
		)
		WHERE tick_last_finished_at = 0 AND EXISTS (
			SELECT 1 FROM agent_tick_runs WHERE agent_id = resident_agents.id AND finished_at > 0
		)`)
	return err
}

func migrateLegacyColumns(ctx context.Context, pool *sql.DB, backend string) error {
	tx, err := pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	columnExists := "SELECT EXISTS (SELECT 1 FROM pragma_table_info(?) WHERE name = ?)"
	dropColumn := " DROP COLUMN "
	if backend == dialect.Postgres {
		columnExists = "SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_attribute WHERE attrelid = pg_catalog.to_regclass($1) AND attname = $2 AND NOT attisdropped)"
		dropColumn += "IF EXISTS "
	}
	if err := migrateBillingCatalog(ctx, tx, columnExists, backend); err != nil {
		return err
	}
	for _, field := range []struct{ table, column string }{
		{"sessions", "expires_at"},
		{"library_bookmarks", "opened_at"},
		{"runtime_settings", "session_ttl_ns"},
		{"runtime_settings", "billing"},
		{"runtime_settings", "quota_storage_bytes"},
		{"runtime_settings", "quota_tokens_per_month"},
		{"runtime_settings", "search_enabled"},
		{"runtime_settings", "speech_enabled"},
		{"runtime_settings", "document_enabled"},
		{"resident_agents", "tick_memory"},
		{"resident_agents", "tick_context_version"},
		{"agent_tick_runs", "context_version"},
		{"index_documents", "body"},
		{"index_documents", "search_body"},
		{"wiki_search_documents", "body"},
	} {
		var exists bool
		if err := tx.QueryRowContext(ctx, columnExists, field.table, field.column).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			continue
		}
		if field.table == "sessions" && field.column == "expires_at" {
			// Do not reactivate credentials that expired before the upgrade.
			if _, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE expires_at <= $1", time.Now().UnixMilli()); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "DROP INDEX IF EXISTS sessions_expiry"); err != nil {
				return err
			}
		}
		if field.table == "library_bookmarks" {
			if _, err := tx.ExecContext(ctx, "DELETE FROM library_bookmarks WHERE NOT favorite"); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "DROP INDEX IF EXISTS librarybookmark_account_id_opened_at"); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "ALTER TABLE "+field.table+dropColumn+field.column); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) lockPostgres(ctx context.Context, pool *sql.DB) error {
	conn, err := pool.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire PostgreSQL server connection: %w", err)
	}
	var locked bool
	if err := conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock(hashtextextended(current_schema()::text, $1))", serverLockKey).Scan(&locked); err != nil {
		return errors.Join(fmt.Errorf("acquire PostgreSQL server lock: %w", err), conn.Close())
	}
	if !locked {
		return errors.Join(ErrDatabaseInUse, conn.Close())
	}
	s.serverLock = conn
	return nil
}

func (s *Store) Close() error {
	s.closeOnce.Do(func() {
		s.accounts.close()
		if s.serverLock != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, unlock := s.serverLock.ExecContext(ctx, "SELECT pg_advisory_unlock(hashtextextended(current_schema()::text, $1))", serverLockKey)
			s.closeErr = errors.Join(unlock, s.serverLock.Close())
		}
		s.closeErr = errors.Join(s.closeErr, s.Client.Close())
	})
	return s.closeErr
}

func rejectLegacy(root string) error {
	for _, name := range []string{"clara", "accounts", "conversations", "files", "devices", "routing", "requests", "audit"} {
		path := filepath.Join(root, name+".sqlite3")
		if _, err := os.Lstat(path); err == nil {
			return fmt.Errorf("legacy database %s found; set DATA_ROOT to a fresh directory", path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func connect(root, databaseURL string, initialize bool) (string, *sql.DB, error) {
	if databaseURL != "" {
		parsed, err := url.Parse(databaseURL)
		if err != nil || (parsed.Scheme != "postgres" && parsed.Scheme != "postgresql") {
			return "", nil, errors.New("DATABASE_URL must be a PostgreSQL connection URL")
		}
		if strings.Trim(parsed.Path, "/") == "" && parsed.Query().Get("dbname") == "" {
			return "", nil, errors.New("DATABASE_URL must explicitly name a PostgreSQL database")
		}
		cfg, err := pgx.ParseConfig(databaseURL)
		if err != nil || cfg.Database == "" {
			return "", nil, errors.New("DATABASE_URL must identify a valid PostgreSQL database")
		}
		return dialect.Postgres, stdlib.OpenDB(*cfg), nil
	}
	path := filepath.Join(root, SQLiteFilename)
	if initialize {
		if err := os.MkdirAll(root, 0o700); err != nil {
			return "", nil, err
		}
		file, err := os.OpenFile(path, os.O_CREATE|os.O_RDONLY, 0o600)
		if err != nil {
			return "", nil, err
		}
		if err := file.Close(); err != nil {
			return "", nil, err
		}
	} else if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return "", nil, errors.New("database not initialized; start the workspace server first")
	} else if err != nil {
		return "", nil, err
	}
	params := url.Values{"mode": {"rw"}, "_pragma": {"busy_timeout(5000)", "foreign_keys(1)", "synchronous(FULL)"}, "_txlock": {"immediate"}}
	uri := url.URL{Scheme: "file", Path: path, RawQuery: params.Encode()}
	pool, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return "", nil, err
	}
	pool.SetMaxOpenConns(4)
	return dialect.SQLite, pool, nil
}

func (s *Store) Dialect() string { return s.dialect }

func (s *Store) seed(ctx context.Context) error {
	return s.Write(ctx, func(tx *ent.Tx) error {
		if err := tx.Installation.Create().SetID(installationID).OnConflictColumns(installation.FieldID).Ignore().Exec(ctx); err != nil {
			return err
		}
		if err := tx.AuditSetting.Create().SetID(1).OnConflictColumns(auditsetting.FieldID).Ignore().Exec(ctx); err != nil {
			return err
		}
		return tx.RequestSetting.Create().SetID(1).OnConflictColumns(requestsetting.FieldID).Ignore().Exec(ctx)
	})
}

func (s *Store) Write(ctx context.Context, run func(*ent.Tx) error) error {
	return s.transact(ctx, nil, run)
}

func (s *Store) Read(ctx context.Context, run func(*ent.Tx) error) error {
	opts := &sql.TxOptions{ReadOnly: true}
	if s.dialect == dialect.Postgres {
		opts.Isolation = sql.LevelRepeatableRead
	}
	return s.transact(ctx, opts, run)
}

func (s *Store) transact(ctx context.Context, opts *sql.TxOptions, run func(*ent.Tx) error) (err error) {
	// Queue SQLite's IMMEDIATE writers before they can exhaust busy_timeout.
	if s.sqliteWrites != nil && (opts == nil || !opts.ReadOnly) {
		select {
		case s.sqliteWrites <- struct{}{}:
			defer func() { <-s.sqliteWrites }()
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	tx, err := s.Client.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	finished := false
	defer func() {
		if !finished {
			if rollback := tx.Rollback(); rollback != nil && !errors.Is(rollback, sql.ErrTxDone) {
				err = errors.Join(err, rollback)
			}
		}
	}()
	if err := run(tx); err != nil {
		return err
	}
	err = tx.Commit()
	finished = true
	return err
}
