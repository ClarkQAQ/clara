package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"clara/pkg/core/acptransport"
	"clara/pkg/model"

	"clara/internal/coding"
	"clara/internal/deviceagent"
	"clara/internal/setting"
	"clara/internal/terminal"
)

type arguments struct {
	cwd, command, id, model, instance string
	overrides                         []string
	demo, help, version               bool
}

func parse(args []string, stderr io.Writer) (arguments, error) {
	var options arguments
	flags := flag.NewFlagSet("clara-code", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {}
	for _, name := range []string{"c", "config"} {
		flags.Func(name, "override a config key (repeatable)", func(v string) error {
			options.overrides = append(options.overrides, v)
			return nil
		})
	}
	for _, name := range []string{"m", "model"} {
		flags.StringVar(&options.model, name, "", "model ID")
	}
	flags.StringVar(&options.cwd, "cwd", ".", "working directory")
	flags.BoolVar(&options.demo, "demo", false, "use the built-in demo model")
	flags.BoolVar(&options.help, "help", false, "show usage")
	flags.BoolVar(&options.version, "version", false, "show version")
	var rest []string
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if arg == "--" {
			rest = append(rest, args...)
			break
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			items := []string{arg}
			name, _, assigned := strings.Cut(strings.TrimLeft(arg, "-"), "=")
			if f := flags.Lookup(name); f != nil && !assigned && len(args) > 0 {
				if boolean, ok := f.Value.(interface{ IsBoolFlag() bool }); !ok || !boolean.IsBoolFlag() {
					items = append(items, args[0])
					args = args[1:]
				}
			}
			if err := flags.Parse(items); errors.Is(err, flag.ErrHelp) {
				options.help = true
			} else if err != nil {
				return options, err
			}
			continue
		}
		rest = append(rest, arg)
	}
	if options.help || options.version {
		return options, nil
	}
	if len(rest) == 0 {
		return options, nil
	}
	options.command = rest[0]
	switch options.command {
	case "login":
		if len(rest) <= 2 {
			if len(rest) == 2 {
				options.instance = rest[1]
			}
			return options, nil
		}
	case "acp", "device", "logout":
		if len(rest) == 1 {
			return options, nil
		}
	case "resume":
		if len(rest) <= 2 {
			if len(rest) == 2 {
				options.id = rest[1]
			}
			return options, nil
		}
	}
	return options, errors.New("unexpected arguments (see --help)")
}

// Run starts the CLI with process-owned streams and a build version.
func Run(ctx context.Context, args []string, input, output, stderr *os.File, version string) error {
	if len(args) > 0 && args[0] == "__acp_exec" {
		return acptransport.Exec(ctx, args[1:])
	}
	options, err := parse(args, stderr)
	if err != nil {
		return err
	}
	if options.version {
		_, err := fmt.Fprintln(output, "Clara Code "+version)
		return err
	}
	if options.help {
		_, err := fmt.Fprint(output, `Clara Code

Usage:
  clara-code [--cwd DIR] [--demo]
  clara-code resume [ID] [--cwd DIR] [--demo]
  clara-code acp [--demo]
  clara-code login [CLOUD_ORIGIN]
  clara-code logout
  clara-code device       Connect in the foreground with a tray icon when available
  clara-code --version

Options:
  -c, --config KEY=VALUE  Override configuration (repeatable)
  -m, --model ID          Select model
`)
		return err
	}
	switch options.command {
	case "device", "login", "logout":
		return runCloud(ctx, options, output, stderr)
	}
	workspace, err := coding.ResolveWorkspace(options.cwd)
	if err != nil {
		return err
	}
	config, err := setting.LoadWith(ctx, setting.LoadOptions{Cwd: workspace.Cwd, Root: workspace.Root, Overrides: options.overrides, Model: options.model, SkipCloud: options.demo, DeferCloud: true})
	if err != nil {
		return err
	}
	host := coding.Host{Config: config}
	if options.demo {
		host.Config.Options.Reload = false
		host.Config.Providers = nil
		host.Config.ModelProvider = ""
		host.Config.DefaultModel = "demo"
		host.Config.Models = map[string]setting.Model{"demo": {ID: "demo"}}
		host.Models = func(context.Context, string) (model.LanguageModel, error) { return coding.DemoModel{}, nil }
	}
	if options.command == "acp" {
		slog.SetDefault(diagnosticLogger(stderr))
		return host.ServeACP(ctx, input, output, version)
	}
	// MCP and ACP SDK diagnostics must not write over the inline composer.
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	return terminal.Run(ctx, terminal.Options{
		Input: input, Output: output, Host: host, Workspace: workspace, Version: version,
		Resume: options.id, PickSession: options.command == "resume" && options.id == "",
	})
}

func printLoginURL(stderr io.Writer, address string) {
	fmt.Fprintln(stderr, "Open this link to sign in to Clara Cloud:", address)
}

func runCloud(ctx context.Context, options arguments, output, stderr io.Writer) error {
	home, err := setting.Home()
	if err != nil {
		return err
	}
	timeouts, err := setting.UserTimeouts(home, options.overrides)
	if err != nil {
		return err
	}
	ctx = timeouts.Context(ctx)
	if options.command == "device" {
		return runDevice(ctx, home, stderr)
	}
	if options.command == "logout" {
		if err := deviceagent.Logout(ctx, home); err != nil {
			return err
		}
		_, err := fmt.Fprintln(output, "Signed out of Clara Cloud.")
		return err
	}
	session, err := deviceagent.Login(ctx, home, options.instance, func(address string) { printLoginURL(stderr, address) })
	if err != nil {
		return err
	}
	catalog, err := setting.FetchCloudCatalog(ctx, home, session)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		current, readErr := deviceagent.ReadSession(home)
		if readErr != nil || current != session {
			return err
		}
		fmt.Fprintln(stderr, "Cloud model catalog unavailable:", err)
	} else if len(catalog.Models) == 0 {
		fmt.Fprintln(stderr, "No Cloud models available.")
	}
	_, err = fmt.Fprintln(output, "Signed in to", session.Instance)
	return err
}
