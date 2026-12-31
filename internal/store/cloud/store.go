// Package cloud manages the Clara Cloud database and its transactions.
package cloud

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

	ent "clara/ent/cloud"
	"clara/ent/cloud/auditsetting"
	"clara/ent/cloud/containerstate"
	"clara/ent/cloud/conversation"
	"clara/ent/cloud/installation"
	"clara/ent/cloud/requestsetting"
	"clara/ent/cloud/run"
	_ "clara/ent/cloud/runtime"
	"clara/ent/cloud/submission"
	"clara/internal/selected/account/cloud/profiles"
	"clara/internal/store/schemaext"
	"clara/pkg/core"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	entschema "entgo.io/ent/dialect/sql/schema"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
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
	dialect string
	*profiles.Cache
	watches      eventWatches
	pages        pageWatchers
	serverLock   *sql.Conn
	sqliteWrites chan struct{}
	sqlite       *sqliteConnector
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
	store := &Store{}
	backend, pool, err := store.connect(root, cfg.DatabaseURL, initialize)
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
	store.Client = ent.NewClient(ent.Driver(driver))
	store.dialect = backend
	store.Cache = profiles.New(store.Client)
	store.initPageChanges()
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
	if err := checkFileLayout(ctx, pool, backend); err != nil {
		return nil, err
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
		if err := store.Schema.Create(ctx, entschema.WithDiffHook(schemaext.PreserveDetached)); err != nil {
			return nil, fmt.Errorf("initialize Ent schema: %w", err)
		}
		if err := store.backfillBranchGroups(ctx); err != nil {
			return nil, fmt.Errorf("initialize branch message groups: %w", err)
		}
		if err := store.seed(ctx); err != nil {
			return nil, fmt.Errorf("initialize database defaults: %w", err)
		}
	} else if initialized, err := store.Installation.Query().Where(installation.IDEQ(installationID)).Exist(ctx); err != nil || !initialized {
		return nil, errors.New("database not initialized; start the workspace server with this database configuration first")
	}
	ready = true
	return store, nil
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
		s.Cache.Close()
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

// Ent's additive initialization cannot translate an existing multi-store layout.
func checkFileLayout(ctx context.Context, pool *sql.DB, backend string) error {
	query := "SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type='table' AND name='files')"
	if backend == dialect.Postgres {
		query = "SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = 'files')"
	}
	var exists bool
	if err := pool.QueryRowContext(ctx, query).Scan(&exists); err != nil || !exists {
		return err
	}
	rows, err := pool.QueryContext(ctx, "SELECT namespace, media_class, okf_header FROM files WHERE 1=0")
	if err != nil {
		return fmt.Errorf("incompatible files layout, initialize a fresh database and import the administration backup: %w", err)
	}
	return rows.Close()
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

func (s *Store) connect(root, databaseURL string, initialize bool) (string, *sql.DB, error) {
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
	connector, err := newSQLiteConnector(path)
	if err != nil {
		return "", nil, err
	}
	s.sqlite = connector
	pool := sql.OpenDB(connector)
	pool.SetMaxOpenConns(4)
	return dialect.SQLite, pool, nil
}

func (s *Store) Dialect() string { return s.dialect }

func migrateSwarmMode(ctx context.Context, tx *ent.Tx) error {
	const previous = "ultra"
	if err := tx.Conversation.Update().Where(conversation.RuntimeModeEQ(previous)).SetRuntimeMode(core.Swarm).Exec(ctx); err != nil {
		return err
	}
	if err := tx.Submission.Update().Where(submission.RuntimeModeEQ(previous)).SetRuntimeMode(core.Swarm).Exec(ctx); err != nil {
		return err
	}
	return tx.Run.Update().Where(run.RuntimeModeEQ(previous)).SetRuntimeMode(core.Swarm).Exec(ctx)
}

func (s *Store) seed(ctx context.Context) error {
	return s.Write(ctx, func(tx *ent.Tx) error {
		if err := migrateSwarmMode(ctx, tx); err != nil {
			return fmt.Errorf("migrate swarm reasoning selections: %w", err)
		}
		if err := tx.Installation.Create().SetID(installationID).OnConflictColumns(installation.FieldID).Ignore().Exec(ctx); err != nil {
			return err
		}
		if err := tx.ContainerState.Create().SetID(1).SetData([]byte("{}")).OnConflictColumns(containerstate.FieldID).Ignore().Exec(ctx); err != nil {
			return err
		}
		if err := migrateContainerNodes(ctx, tx); err != nil {
			return fmt.Errorf("migrate container nodes: %w", err)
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
	tx, err := s.BeginTx(ctx, opts)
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
