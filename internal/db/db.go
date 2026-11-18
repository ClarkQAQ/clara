package db

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"

	"clara-cloud/internal/db/query"
	"modernc.org/sqlite"
)

//go:embed *.sql
var schemas embed.FS

type Module string

const (
	Accounts      Module = "accounts"
	Conversations Module = "conversations"
	Files         Module = "files"
	Devices       Module = "devices"
	Routing       Module = "routing"
	Requests      Module = "requests"
	Audit         Module = "audit"
)

var modules = []Module{Accounts, Conversations, Files, Devices, Routing, Requests, Audit}

type Store struct {
	*sql.DB
	Q      *query.Queries
	module Module
	group  *databases
}

type databases struct {
	root    string
	stores  map[Module]*Store
	changes conversationChanges
}

func Open(ctx context.Context, root string) (*Store, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(root, "clara.sqlite3")); err == nil {
		return nil, errors.New("legacy clara.sqlite3 found; set DATA_ROOT to a fresh directory")
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	group := &databases{root: root, stores: make(map[Module]*Store)}
	for _, module := range modules {
		pool, err := group.openPool(module, module == Conversations)
		if err != nil {
			group.close()
			return nil, err
		}
		pool.SetMaxOpenConns(4)
		store := &Store{DB: pool, Q: query.New(pool), module: module, group: group}
		group.stores[module] = store
		if err := store.init(ctx); err != nil {
			group.close()
			return nil, fmt.Errorf("%s database: %w", module, err)
		}
	}
	if err := group.stores[Conversations].migrateLibraryAttachments(ctx); err != nil {
		group.close()
		return nil, fmt.Errorf("library attachment migration: %w", err)
	}
	return group.stores[Accounts], nil
}

func openPool(root string, module Module) (*sql.DB, error) {
	return (&databases{root: root}).openPool(module, false)
}

func (d *databases) openPool(module Module, watchConversations bool) (*sql.DB, error) {
	path := filepath.Join(d.root, string(module)+".sqlite3")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDONLY, 0600)
	if err != nil {
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_pragma=journal_mode(DELETE)&_pragma=synchronous(FULL)&_txlock=immediate"}
	connector, err := sqlite.NewConnector(uri.String())
	if err != nil {
		return nil, err
	}
	if watchConversations {
		connector = conversationConnector{Connector: connector, primary: module == Conversations, changes: &d.changes}
	}
	return sql.OpenDB(connector), nil
}

func (s *Store) init(ctx context.Context) error {
	return s.Transaction(ctx, func(tx *sql.Tx) error {
		var version int
		if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
			return err
		}
		latest := 1
		if s.module == Accounts || s.module == Conversations || s.module == Requests || s.module == Audit || s.module == Files {
			latest = 2
		}
		if s.module == Accounts || s.module == Conversations {
			latest = 3
		}
		if s.module == Accounts {
			latest = 4
		}
		if s.module == Files {
			latest = 4
		}
		if s.module == Conversations {
			latest = 28
		}
		if version < 0 || version > latest {
			return fmt.Errorf("unknown SQLite schema version %d", version)
		}
		if version == 0 {
			schema, err := schemas.ReadFile(string(s.module) + ".sql")
			if err != nil {
				return err
			}
			if slices.Contains(OwnerModules(), s.module) {
				owners, err := schemas.ReadFile("owners.sql")
				if err != nil {
					return err
				}
				schema = append(owners, schema...)
			}
			if _, err := tx.ExecContext(ctx, string(schema)); err != nil {
				return err
			}
		}
		for next := max(2, version+1); next <= latest; next++ {
			schema, err := schemas.ReadFile(fmt.Sprintf("%s_v%d.sql", s.module, next))
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, string(schema)); err != nil {
				return err
			}
		}
		if version == latest {
			return nil
		}
		_, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version=%d", latest))
		return err
	})
}

func (s *Store) For(module Module) *Store { return s.group.stores[module] }

func (s *Store) Close() error { return s.group.close() }

func (d *databases) close() error {
	var err error
	for _, store := range d.stores {
		err = errors.Join(err, store.DB.Close())
	}
	return err
}

func (s *Store) Transaction(ctx context.Context, run func(*sql.Tx) error) error {
	return transact(ctx, s.DB, run)
}

type beginner interface {
	BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
}

func transact(ctx context.Context, db beginner, run func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := run(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// Atomic opens a dedicated connection so attached schemas never leak into the regular pools.
func (s *Store) Atomic(ctx context.Context, attach []Module, run func(*sql.Tx) error) error {
	pool, err := s.group.openPool(s.module, s.module == Conversations || slices.Contains(attach, Conversations))
	if err != nil {
		return err
	}
	defer pool.Close()
	conn, err := pool.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	for _, module := range modules {
		if module == s.module || !slices.Contains(attach, module) {
			continue
		}
		path := filepath.Join(s.group.root, string(module)+".sqlite3")
		if _, err := conn.ExecContext(ctx, "ATTACH DATABASE ? AS "+string(module), path); err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, "PRAGMA "+string(module)+".synchronous=FULL"); err != nil {
			return err
		}
	}
	return transact(ctx, conn, run)
}

// OwnerModules keep local foreign keys so late writes cannot recreate a deleted account.
func OwnerModules() []Module { return []Module{Conversations, Files, Devices} }

func AddOwners(ctx context.Context, tx *sql.Tx, account string) error {
	for _, module := range OwnerModules() {
		if _, err := tx.ExecContext(ctx, "INSERT INTO "+string(module)+".account_owners(id) VALUES(?)", account); err != nil {
			return err
		}
	}
	return nil
}
