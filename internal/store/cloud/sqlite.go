package cloud

import (
	"context"
	"database/sql/driver"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"modernc.org/sqlite"
)

const DefaultSQLiteBusyTimeout = 5 * time.Second

// SetSQLiteBusyTimeout affects new connections and the next checkout of pooled
// connections. Active transactions keep their original lock wait.
func (s *Store) SetSQLiteBusyTimeout(revision int64, timeout time.Duration) {
	c := s.sqlite
	if c == nil {
		return
	}
	// Settings may be published out of order after the database commits.
	c.mu.Lock()
	defer c.mu.Unlock()
	if revision >= c.revision {
		c.revision = revision
		c.busyMS.Store(timeout.Milliseconds())
	}
}

type sqliteConnector struct {
	driver.Connector
	dsn      string
	mu       sync.Mutex
	revision int64
	busyMS   atomic.Int64
}

func newSQLiteConnector(path string) (*sqliteConnector, error) {
	params := url.Values{"mode": {"rw"}, "_pragma": {"foreign_keys(1)", "synchronous(FULL)"}, "_txlock": {"immediate"}}
	uri := url.URL{Scheme: "file", Path: path, RawQuery: params.Encode()}
	base, err := sqlite.NewConnector(uri.String())
	if err != nil {
		return nil, err
	}
	c := &sqliteConnector{Connector: base, dsn: uri.String()}
	c.busyMS.Store(DefaultSQLiteBusyTimeout.Milliseconds())
	return c, nil
}

func (c *sqliteConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Apply the lock wait before SQLite processes any other pragmas.
	ms := c.busyMS.Load()
	conn, err := c.Driver().Open(c.dsn + "&_busy_timeout=" + strconv.FormatInt(ms, 10))
	if err != nil {
		return nil, err
	}
	return &sqliteConnection{sqliteDriverConn: conn.(sqliteDriverConn), current: &c.busyMS, applied: ms}, nil
}

// Forward modernc's optional interfaces, including cancellation and validation.
type sqliteDriverConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.Pinger
	driver.SessionResetter
	driver.Validator
}

type sqliteConnection struct {
	sqliteDriverConn
	current *atomic.Int64
	applied int64
}

func (c *sqliteConnection) Unwrap() driver.Conn { return c.sqliteDriverConn }

func (c *sqliteConnection) ResetSession(ctx context.Context) error {
	if err := c.sqliteDriverConn.ResetSession(ctx); err != nil {
		return err
	}
	ms := c.current.Load()
	if ms == c.applied {
		return nil
	}
	if _, err := c.ExecContext(ctx, "PRAGMA busy_timeout="+strconv.FormatInt(ms, 10), nil); err != nil {
		// database/sql only retries a failed reset when the connection is discarded.
		return driver.ErrBadConn
	}
	c.applied = ms
	return nil
}
