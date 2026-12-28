package codemode

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"strconv"
	"sync"
	"time"

	"github.com/MoeForge/moejs"
	"github.com/MoeForge/moejs/engine"
)

//go:embed globals.js
var globals string

//go:embed discovery.js
var discovery string

var bootstrap = sync.OnceValues(func() (*moejs.Script, error) {
	return moejs.CompileFunction("globals.js", "catalog,invoke,emit,put,get,finish,random,elapsed", globals+"\n"+discovery, moejs.FunctionOptions{})
})

type promise struct {
	resolve, reject func(moejs.Value) error
}

type receipt struct {
	index int
	value any
	err   error
}

type execution struct {
	opts                    Options
	j                       *Journal
	rt                      *moejs.Runtime
	now                     int64
	pending                 []promise
	delivered, next, active int
	recovering              int
	workers                 sync.WaitGroup
	events                  chan receipt
	output                  output
	store, writes           map[string]json.RawMessage
	stopped                 bool
	suspended               error
}

// Run returns partial output even on failure. ErrParked and ErrUncertain
// preserve the journal for a future invocation with the same ID and source.
func Run(ctx context.Context, o Options) (Result, error) {
	j := o.Journal
	if j == nil {
		j = new(Journal)
	}
	if j.Version != "" {
		version, err := j.fingerprint()
		if err != nil || j.Version != version || o.ID != "" && j.ID != o.ID || o.Code != "" && j.Code != o.Code {
			return Result{}, fmt.Errorf("%w: runtime, script or initial state changed", ErrDiverged)
		}
		if j.Result != nil {
			r := *j.Result
			if r.Error != "" {
				return r, errors.New(r.Error)
			}
			return r, nil
		}
		o.Code = j.Code
	}
	d, err := parse(o.Code)
	if err != nil {
		return Result{Text: err.Error(), Preview: err.Error(), Error: err.Error()}, err
	}
	if j.Version == "" {
		if err := j.init(o, d); err != nil {
			return Result{}, err
		}
		if o.Save != nil {
			if err := o.Save(ctx, j); err != nil {
				return Result{}, err
			}
		}
	}
	e := &execution{opts: o, j: j, now: j.StartedAt, events: make(chan receipt), store: maps.Clone(j.Store)}
	if e.store == nil {
		e.store = make(map[string]json.RawMessage)
	}
	runCtx := ctx
	if j.Deadline != 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithDeadline(ctx, time.UnixMilli(j.Deadline))
		defer cancel()
	}
	err = e.run(runCtx)
	if errors.Is(err, errExit) || errors.Is(err, ErrStop) {
		e.stopped = errors.Is(err, ErrStop)
		err = nil
	}
	if e.suspended != nil {
		err = e.suspended
	}
	if errors.Is(err, ErrParked) {
		return e.output.result(d.MaxOutputTokens, j.Calls, nil), err
	}
	if e.suspended == nil && !errors.Is(err, ErrDiverged) {
		for i := range j.Calls {
			c := &j.Calls[i]
			if c.Status == "queued" || c.Status == "running" || c.Status == "parked" {
				c.Status = "cancelled"
			}
		}
	}
	r := e.output.result(d.MaxOutputTokens, j.Calls, err)
	if err == nil {
		r.Store, r.Writes, r.Stopped = e.store, e.writes, e.stopped
	}
	if e.suspended != nil || errors.Is(err, ErrDiverged) {
		return r, err
	}
	j.Result = &r
	if o.Save != nil {
		if saveErr := o.Save(ctx, j); saveErr != nil {
			j.Result = nil
			return r, fmt.Errorf("saving script result: %w", saveErr)
		}
	}
	return r, err
}

var errExit = errors.New("script exited")

func (e *execution) run(ctx context.Context) error {
	script, err := moejs.CompileFunction("codemode.js", "", e.j.Code, moejs.FunctionOptions{Async: true, Context: ctx})
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New(scriptStack(err.Error()))
	}
	e.rt = moejs.NewRuntime(moejs.Options{
		MutableIntrinsics: true,
		TimeZone:          time.UTC,
		Clock:             func() time.Time { return time.UnixMilli(e.now) },
		MaxDynamicSource:  -1,
	})
	ctx, cancel := context.WithCancel(ctx)
	defer e.workers.Wait()
	defer cancel()
	return e.rt.RunContext(ctx, func(rt *moejs.Runtime) error {
		format, err := e.install()
		if err != nil {
			return err
		}
		fn, err := rt.RunScript(script)
		if err != nil {
			return err
		}
		main, err := rt.CallFunction(fn, moejs.Undefined())
		if err != nil {
			return err
		}
		return e.schedule(ctx, main, format)
	})
}

func (e *execution) install() (moejs.Value, error) {
	prelude, err := bootstrap()
	if err != nil {
		return moejs.Undefined(), err
	}
	rt := e.rt
	fn, err := rt.RunScript(prelude)
	if err != nil {
		return moejs.Undefined(), err
	}
	data, err := catalog(e.j.Tools)
	if err != nil {
		return moejs.Undefined(), err
	}
	tools, err := rt.ParseJSON(data)
	if err != nil {
		return moejs.Undefined(), err
	}
	rng := rand.New(rand.NewPCG(e.j.Seed, 0))
	return rt.CallFunction(fn, moejs.Undefined(), tools,
		rt.Function("invoke", 2, e.invoke),
		rt.Function("emit", 2, e.output.emit),
		rt.Function("put", 2, e.put),
		rt.Function("get", 1, func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
			data := e.store[moejs.Arg(args, 0).String()]
			if data == nil {
				return moejs.Undefined(), nil
			}
			return rt.ParseJSON(data)
		}),
		rt.Function("exit", 0, func(_ *moejs.Realm, _ moejs.Value, _ []moejs.Value) (moejs.Value, error) {
			rt.Interrupt(errExit)
			return moejs.Undefined(), rt.Realm().CheckInterrupt()
		}),
		rt.Function("random", 0, func(_ *moejs.Realm, _ moejs.Value, _ []moejs.Value) (moejs.Value, error) {
			return moejs.Number(rng.Float64()), nil
		}),
		rt.Function("now", 0, func(_ *moejs.Realm, _ moejs.Value, _ []moejs.Value) (moejs.Value, error) {
			return moejs.Number(float64(e.now - e.j.StartedAt)), nil
		}))
}

func (e *execution) put(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
	name, v := moejs.Arg(args, 0).String(), moejs.Arg(args, 1)
	if e.writes == nil {
		e.writes = map[string]json.RawMessage{}
	}
	if v.IsUndefined() {
		delete(e.store, name)
		e.writes[name] = nil
	} else {
		raw := json.RawMessage(v.String())
		if !json.Valid(raw) {
			return moejs.Undefined(), errors.New("store() expects a JSON value")
		}
		e.store[name], e.writes[name] = raw, raw
	}
	return moejs.Undefined(), nil
}

func (e *execution) invoke(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
	index := len(e.pending)
	id := e.j.ID + "/c" + strconv.Itoa(index+1)
	name, raw := moejs.Arg(args, 0).String(), json.RawMessage(moejs.Arg(args, 1).String())
	if !json.Valid(raw) {
		return moejs.Undefined(), fmt.Errorf("%s expects JSON arguments", name)
	}
	if index < len(e.j.Calls) {
		old := e.j.Calls[index]
		if old.ID != id || old.Name != name || old.Issued != e.delivered || !sameArgs(raw, old.Args) {
			return e.diverge(id)
		}
	} else {
		if e.delivered < len(e.j.Deliveries) {
			return e.diverge(id)
		}
		e.j.Calls = append(e.j.Calls, Call{ID: id, Name: name, Args: raw, Status: "queued", Issued: e.delivered})
	}
	p, resolve, reject := e.rt.NewPromise()
	e.pending = append(e.pending, promise{resolve, reject})
	return p, nil
}

func (e *execution) diverge(id string) (moejs.Value, error) {
	e.rt.Interrupt(fmt.Errorf("%w at call %s", ErrDiverged, id))
	return moejs.Undefined(), e.rt.Realm().CheckInterrupt()
}

func (e *execution) schedule(ctx context.Context, main, format moejs.Value) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		j := e.j
		if i := len(e.pending); i < len(j.Calls) && j.Calls[i].Issued <= e.delivered {
			return fmt.Errorf("%w: missing %s", ErrDiverged, j.Calls[i].ID)
		}
		state, value, _ := moejs.PromiseResult(main)
		if state != moejs.PromisePending {
			if e.delivered != len(j.Deliveries) || len(e.pending) != len(j.Calls) {
				return fmt.Errorf("%w: script ended before the recorded calls", ErrDiverged)
			}
			if state == moejs.PromiseRejected {
				ex := &moejs.Exception{Value: value}
				if stack := e.rt.StackTrace(ex); stack != "" {
					return errors.New(scriptStack(stack))
				}
				if text, err := e.rt.CallFunction(format, moejs.Undefined(), value, moejs.Bool(true)); err == nil && text.String() != "" {
					return errors.New(text.String())
				}
				return ex
			}
			if !value.IsUndefined() {
				text, err := e.rt.CallFunction(format, moejs.Undefined(), value)
				if err != nil {
					return err
				}
				if !text.IsUndefined() {
					e.output.text = append(e.output.text, text.String())
				}
			}
			return nil
		}
		if e.delivered < len(j.Deliveries) {
			if err := e.deliver(); err != nil {
				return err
			}
			continue
		}
		if len(e.pending) != len(j.Calls) {
			return ErrDiverged
		}
		if err := e.dispatch(ctx); err != nil {
			return err
		}
		if e.active == 0 {
			for _, c := range j.Calls {
				if c.Status == "parked" {
					e.suspended = ErrParked
					return e.suspended
				}
			}
			return errors.New("script is waiting on a promise with no pending tool call")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case r := <-e.events:
			e.active--
			if e.recovering > 0 {
				e.recovering--
			}
			if err := j.record(r.index, r.value, r.err); err != nil {
				e.suspended = err
				return err
			}
			if err := e.save(ctx); err != nil {
				return err
			}
		}
	}
}

func (e *execution) deliver() error {
	d := e.j.Deliveries[e.delivered]
	if d.Index < 0 || d.Index >= len(e.pending) || e.pending[d.Index].resolve == nil {
		return fmt.Errorf("%w at receipt %d", ErrDiverged, e.delivered)
	}
	c := e.j.Calls[d.Index]
	p := e.pending[d.Index]
	e.pending[d.Index] = promise{}
	e.now = max(e.now, d.At)
	e.delivered++
	switch c.Status {
	case "ok":
		if c.Stopped {
			return ErrStop
		}
		v, err := e.rt.ParseJSON(c.Result)
		if err != nil {
			return fmt.Errorf("%w: invalid result for %s", ErrDiverged, c.ID)
		}
		return p.resolve(v)
	case "error":
		v, _ := e.rt.ThrownValue(errors.New(c.Error))
		if len(c.Result) != 0 {
			data, err := e.rt.ParseJSON(c.Result)
			if err != nil {
				return fmt.Errorf("%w: invalid error data for %s", ErrDiverged, c.ID)
			}
			if _, err := v.AsObject().CreateDataProperty(e.rt.Realm(), engine.InternKey("structuredOutput"), data); err != nil {
				return err
			}
		}
		return p.reject(v)
	default:
		return fmt.Errorf("%w: missing result for %s", ErrDiverged, c.ID)
	}
}

func (e *execution) save(ctx context.Context) error {
	if e.opts.Save == nil {
		return nil
	}
	if err := e.opts.Save(ctx, e.j); err != nil {
		e.suspended = fmt.Errorf("saving script journal: %w", err)
		return e.suspended
	}
	return nil
}

func (e *execution) dispatch(ctx context.Context) error {
	j := e.j
	var batch []int
	var recovering bool
dispatch:
	for e.next < len(j.Calls) && (e.opts.Parallel <= 0 || e.active+len(batch) < e.opts.Parallel) {
		i := e.next
		c := j.Calls[i]
		switch c.Status {
		case "ok", "error":
			if e.pending[i].resolve != nil {
				return fmt.Errorf("%w: missing delivery for %s", ErrDiverged, c.ID)
			}
			e.next++
			continue
		case "queued":
			if e.recovering > 0 || recovering {
				break dispatch
			}
		case "running", "parked":
			if e.opts.Recover == nil {
				if c.Status == "parked" {
					e.next++
					continue
				}
				e.suspended = fmt.Errorf("%w: %s (%s)", ErrUncertain, c.ID, c.Name)
				return e.suspended
			}
			if len(batch) > 0 && !recovering {
				return ErrDiverged
			}
			recovering = true
		default:
			return fmt.Errorf("%w: invalid call status for %s", ErrDiverged, c.ID)
		}
		final := j.FinalTool != "" && c.Name == j.FinalTool
		if final && (len(batch) > 0 || e.active > 0) {
			break
		}
		batch = append(batch, i)
		e.next++
		if final {
			break
		}
	}
	if len(batch) == 0 {
		return nil
	}
	if recovering {
		e.recovering += len(batch)
	} else {
		if err := e.save(ctx); err != nil {
			return err
		}
		for _, i := range batch {
			j.Calls[i].Status = "running"
		}
		if err := e.save(ctx); err != nil {
			return err
		}
	}
	for _, i := range batch {
		c := j.Calls[i]
		e.active++
		e.workers.Go(func() { e.call(ctx, i, c, recovering) })
	}
	return nil
}

func (e *execution) call(ctx context.Context, index int, c Call, recovering bool) {
	r := receipt{index: index}
	defer func() {
		if v := recover(); v != nil {
			r.err = fmt.Errorf("%s failed: %v", c.Name, v)
		}
		select {
		case e.events <- r:
		case <-ctx.Done():
		}
	}()
	if ctx.Err() != nil {
		return
	}
	if recovering {
		r.value, r.err = e.opts.Recover(ctx, c)
	} else if e.opts.Call != nil {
		r.value, r.err = e.opts.Call(ctx, c.ID, c.Name, c.Args)
	} else {
		r.err = fmt.Errorf("no host for %s", c.Name)
	}
}
