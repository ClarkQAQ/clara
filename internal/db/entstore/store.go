package entstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"clara-cloud/ent"
	"clara-cloud/ent/auditsetting"
	"clara-cloud/ent/installation"
	"clara-cloud/ent/requestsetting"
	_ "clara-cloud/ent/runtime"
	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

const SQLiteFilename = "clara-ent.sqlite3"

type Config struct {
	DataRoot    string
	DatabaseURL string
}

type Store struct {
	*ent.Client
	dialect string
	watches eventWatches
}

func Open(ctx context.Context, cfg Config) (*Store, error) {
	return open(ctx, cfg, false)
}

func Initialize(ctx context.Context, cfg Config) (*Store, error) {
	return open(ctx, cfg, true)
}

func open(ctx context.Context, cfg Config, initialize bool) (*Store, error) {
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
	store := &Store{Client: ent.NewClient(ent.Driver(entsql.OpenDB(backend, pool))), dialect: backend}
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
		if err := store.Client.Schema.Create(ctx); err != nil {
			return nil, fmt.Errorf("initialize Ent schema: %w", err)
		}
		if err := store.seed(ctx); err != nil {
			return nil, fmt.Errorf("initialize database defaults: %w", err)
		}
	} else if initialized, err := store.Installation.Query().Where(installation.IDEQ("clara")).Exist(ctx); err != nil || !initialized {
		return nil, errors.New("database not initialized; start Clara Cloud with this database configuration first")
	}
	ready = true
	return store, nil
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
		if err := os.MkdirAll(root, 0700); err != nil {
			return "", nil, err
		}
		file, err := os.OpenFile(path, os.O_CREATE|os.O_RDONLY, 0600)
		if err != nil {
			return "", nil, err
		}
		if err := file.Close(); err != nil {
			return "", nil, err
		}
	} else if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return "", nil, errors.New("database not initialized; start Clara Cloud first")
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
		if err := tx.Installation.Create().SetID("clara").OnConflictColumns(installation.FieldID).Ignore().Exec(ctx); err != nil {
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
