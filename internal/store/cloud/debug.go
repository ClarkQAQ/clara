package cloud

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"log/slog"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
)

type omitDebugLogs struct{}

// WithoutDebugLogging silences Ent driver logs for operations using the returned context.
func WithoutDebugLogging(ctx context.Context) context.Context {
	return context.WithValue(ctx, omitDebugLogs{}, true)
}

type debugStatements struct {
	dialect.ExecQuerier
	logger *slog.Logger
	name   string
}

func (d debugStatements) Exec(ctx context.Context, query string, args, result any) error {
	if !d.enabled(ctx) {
		return d.ExecQuerier.Exec(ctx, query, args, result)
	}
	start := time.Now()
	err := d.ExecQuerier.Exec(ctx, query, args, result)
	d.statement(ctx, "Exec", query, args, time.Since(start))
	return err
}

func (d debugStatements) Query(ctx context.Context, query string, args, result any) error {
	if !d.enabled(ctx) {
		return d.ExecQuerier.Query(ctx, query, args, result)
	}
	start := time.Now()
	err := d.ExecQuerier.Query(ctx, query, args, result)
	d.statement(ctx, "Query", query, args, time.Since(start))
	return err
}

func (d debugStatements) enabled(ctx context.Context) bool {
	return ctx.Value(omitDebugLogs{}) == nil && d.logger.Enabled(ctx, slog.LevelDebug)
}

func (d debugStatements) statement(ctx context.Context, operation, query string, args any, elapsed time.Duration) {
	message := fmt.Sprintf("%s.%s: query=%s args=%v", d.name, operation, query, debugArguments(args))
	record := slog.NewRecord(time.Now(), slog.LevelDebug, message, statementCaller())
	record.AddAttrs(slog.Duration("duration", elapsed))
	_ = d.logger.Handler().Handle(ctx, record)
}

func statementCaller() uintptr {
	var stack [48]uintptr
	// Skip runtime.Callers, this helper, and the two debugStatements frames.
	n := runtime.Callers(4, stack[:])
	for _, pc := range stack[:n] {
		frame, _ := runtime.CallersFrames([]uintptr{pc}).Next()
		name := frame.Function
		// Page notification hooks wrap the write. Report its original caller.
		if strings.HasSuffix(frame.File, "/internal/store/cloud/page_changes.go") {
			continue
		}
		if strings.HasPrefix(name, "clara/internal/") || strings.HasPrefix(name, "main.") {
			return pc
		}
	}
	return 0
}

func (d debugStatements) event(ctx context.Context, message string) {
	if ctx.Value(omitDebugLogs{}) == nil {
		d.logger.DebugContext(ctx, message)
	}
}

func debugArguments(args any) any {
	values, ok := args.([]any)
	if !ok {
		return args
	}
	var display []any
	for i, arg := range values {
		value := reflect.ValueOf(arg)
		if value.Kind() != reflect.Slice || value.Type().Elem().Kind() != reflect.Uint8 {
			continue
		}
		if display == nil {
			display = slices.Clone(values)
		}
		display[i] = nil
		if !value.IsNil() {
			display[i] = fmt.Sprintf("<%d bytes>", value.Len())
		}
	}
	if display != nil {
		return display
	}
	return args
}

type debugDriver struct {
	debugStatements
	driver *entsql.Driver
}

func (d *debugDriver) Dialect() string { return d.driver.Dialect() }
func (d *debugDriver) Close() error    { return d.driver.Close() }

func (d *debugDriver) Tx(ctx context.Context) (dialect.Tx, error) {
	return d.beginTx(ctx, nil, "Tx")
}

func (d *debugDriver) BeginTx(ctx context.Context, opts *sql.TxOptions) (dialect.Tx, error) {
	return d.beginTx(ctx, opts, "BeginTx")
}

func (d *debugDriver) beginTx(ctx context.Context, opts *sql.TxOptions, operation string) (dialect.Tx, error) {
	tx, err := d.driver.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	id := "(" + rand.Text() + ")"
	d.event(ctx, "driver."+operation+id+": started")
	return &debugTx{
		debugStatements: debugStatements{ExecQuerier: tx, logger: d.logger, name: "Tx" + id},
		tx:              tx,
		ctx:             ctx,
	}, nil
}

type debugTx struct {
	debugStatements
	tx  dialect.Tx
	ctx context.Context
}

func (t *debugTx) Commit() error {
	t.event(t.ctx, t.name+": committed")
	return t.tx.Commit()
}

func (t *debugTx) Rollback() error {
	t.event(t.ctx, t.name+": rollbacked")
	return t.tx.Rollback()
}
