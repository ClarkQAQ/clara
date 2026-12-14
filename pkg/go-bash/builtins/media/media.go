// Package media runs the embedded FFmpeg and FFprobe commands on the shell filesystem.
package media

import (
	"context"
	"errors"
	"path"
	"runtime"
	"sync"

	"clara/pkg/go-bash/command"
	"clara/pkg/go-bash/internal/builtinutil"

	"codeberg.org/gruf/go-ffmpreg/embed"
	"codeberg.org/gruf/go-ffmpreg/wasm"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/experimental"
	"github.com/tetratelabs/wazero/experimental/sysfs"
)

func init() {
	command.RegisterBuiltin(command.Define("ffmpeg", run))
	command.RegisterBuiltin(command.Define("ffprobe", run))
}

type engine struct {
	ready   chan struct{}
	runtime wazero.Runtime
	module  wazero.CompiledModule
	err     error
}

// A canceled first caller can leave without interrupting compilation for other shells.
var loadEngine = sync.OnceValue(func() *engine {
	e := &engine{ready: make(chan struct{})}
	go func() {
		defer close(e.ready)
		ctx := experimental.WithCompilationWorkers(context.Background(), runtime.GOMAXPROCS(0)/4)
		e.runtime, e.err = wasm.NewRuntime(ctx, wazero.NewRuntimeConfig().WithCloseOnContextDone(true))
		if e.err != nil {
			return
		}
		e.module, e.err = e.runtime.CompileModule(ctx, embed.B())
		if e.err != nil {
			_ = e.runtime.Close(ctx)
		}
	}()
	return e
})

func run(ctx context.Context, args []string, c *command.Context) command.Result {
	name := path.Base(args[0])
	e := loadEngine()
	select {
	case <-ctx.Done():
		return builtinutil.Errorf(c.Stderr, name, 1, "%v", ctx.Err())
	case <-e.ready:
	}
	if e.err != nil {
		return builtinutil.Errorf(c.Stderr, name, 1, "initialize media runtime: %v", e.err)
	}
	fs := newFilesystem(c.FS)
	code, err := wasm.Run(ctx, e.runtime, e.module, wasm.Args{
		Name: name, Args: resolvePaths(name, c.Cwd, args[1:]),
		Stdin: c.Stdin, Stdout: c.Stdout, Stderr: c.Stderr,
		Config: func(cfg wazero.ModuleConfig) wazero.ModuleConfig {
			mount := wazero.NewFSConfig().(sysfs.FSConfig).WithSysFSMount(fs, "/")
			return cfg.WithFSConfig(mount).WithSysWalltime().WithSysNanotime().WithSysNanosleep()
		},
	})
	if err := errors.Join(ctx.Err(), err, fs.Err()); err != nil {
		return builtinutil.Errorf(c.Stderr, name, 1, "%v", err)
	}
	return command.Result{ExitCode: int(code)}
}
