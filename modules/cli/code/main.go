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

	"clara/internal/selected/coding/code"
	"clara/internal/selected/devices/code"
	"clara/internal/selected/devices/code/loginui"
	"clara/internal/selected/devices/code/tray"
	"clara/internal/selected/settings/code"
	"clara/internal/selected/terminal/code"
	"clara/pkg/core/acptransport"
	"clara/pkg/model"
	"github.com/samber/do/v2"
)

type acpRunner func(coding.Host, context.Context, io.Reader, io.Writer, string) error
type terminalRunner func(context.Context, terminal.Options) error
type deviceRunner func(context.Context, *deviceagent.Connector, io.Writer) error

type arguments struct {
	catalog                 *terminal.CatalogRequest
	cwd, command, id, model string
	login                   deviceagent.LoginOptions
	overrides               []string
	demo, help, version     bool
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
	flags.StringVar(&options.login.Method, "method", "", "Cloud login method (browser or device-code)")
	flags.StringVar(&options.cwd, "cwd", ".", "working directory")
	flags.BoolVar(&options.demo, "demo", false, "use the built-in demo model")
	flags.BoolVar(&options.help, "help", false, "show usage")
	flags.BoolVar(&options.version, "version", false, "show version")
	var rest []string
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if len(rest) == 0 && (arg == "provider" || arg == "model") {
			req, err := terminal.ParseCatalog(append([]string{arg}, args...), true)
			if err != nil {
				return options, err
			}
			options.command, options.catalog = arg, req
			if req.Cwd != "" {
				options.cwd = req.Cwd
			}
			if req.Help {
				options.help = true
			}
			return options, nil
		}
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
	if options.login.Method != "" && (len(rest) == 0 || rest[0] != "login" && rest[0] != "device") {
		return options, errors.New("--method is unavailable for this command")
	}
	if len(rest) == 0 {
		return options, nil
	}
	options.command = rest[0]
	switch options.command {
	case "login":
		if len(rest) <= 2 {
			if len(rest) == 2 {
				options.login.Instance = rest[1]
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
  clara-code provider [list|show|add|edit|remove] [ID] [--project]
  clara-code model [list|show|add|edit|remove|fetch] [--provider ID] [ALIAS...] [--project]
  clara-code acp [--demo]
  clara-code login [CLOUD_ORIGIN] [--method browser|device-code]
  clara-code logout
  clara-code device [--method browser|device-code]  Connect in the foreground with a tray icon when available
  clara-code --version

Options:
  -c, --config KEY=VALUE  Override configuration (repeatable)
  -m, --model ID          Select model

Catalog options:
  --cwd DIR               Use DIR as the current project
  --project               Edit DIR/.clara instead of global files
  provider add|edit ID    --base-url URL [--protocol responses|completions] [--name NAME] [--api-key KEY]
  model add|edit ALIAS    [--id UPSTREAM_ID] [--name NAME] [--context-window N] [--max-output-tokens N]
  model add ALIAS...      --default ALIAS for the first batch
  model fetch             Select models interactively or pipe candidate IDs
  remove                  [--replace ALIAS] [--replace-provider ID] [--yes]
`)
		return err
	}
	switch options.command {
	case "device", "login", "logout":
		if options.login.Instance == "" || options.login.Method == "" {
			options.login.Prompt = loginui.Prompt(input, stderr)
		}
		return runCloud(ctx, options, output, stderr)
	}
	i := do.New()
	do.Provide(i, func(do.Injector) (coding.Workspace, error) { return coding.ResolveWorkspace(options.cwd) })
	do.Provide(i, func(i do.Injector) (setting.Config, error) {
		workspace := do.MustInvoke[coding.Workspace](i)
		return setting.LoadWith(ctx, setting.LoadOptions{
			Cwd: workspace.Cwd, Root: workspace.Root, Overrides: options.overrides, Model: options.model,
			SkipCloud: options.demo, DeferCloud: true,
		})
	})
	do.Provide(i, func(i do.Injector) (coding.Host, error) {
		host := coding.Host{Config: do.MustInvoke[setting.Config](i)}
		if options.demo {
			host.Config.Options.Reload = false
			host.Config.Providers = nil
			host.Config.ModelProvider = ""
			host.Config.DefaultModel = "demo"
			host.Config.Models = map[string]setting.Model{"demo": {ID: "demo"}}
			host.Models = func(context.Context, string) (model.LanguageModel, error) { return coding.DemoModel{}, nil }
		}
		return host, nil
	})
	if options.command == "acp" {
		host, err := do.Invoke[coding.Host](i)
		if err != nil {
			return err
		}
		slog.SetDefault(diagnosticLogger(stderr))
		return serveACP(host, ctx, input, output, version)
	}
	ui, err := do.InvokeStruct[terminal.Options](i)
	if err != nil {
		return err
	}
	ui.Input, ui.Output, ui.Version = input, output, version
	ui.Resume, ui.PickSession = options.id, options.command == "resume" && options.id == ""
	// MCP and ACP SDK diagnostics must not write over the inline composer.
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if options.catalog != nil {
		return runCatalog(ctx, ui, options.catalog, stderr)
	}
	return runTerminal(ctx, ui)
}

func runCloud(ctx context.Context, options arguments, output, stderr io.Writer) error {
	i := do.New()
	do.Provide(i, func(do.Injector) (string, error) { return setting.Home() })
	do.Provide(i, func(i do.Injector) (setting.Timeouts, error) {
		return setting.UserTimeouts(do.MustInvoke[string](i), options.overrides)
	})
	do.Provide(i, func(i do.Injector) (*deviceagent.Connector, error) { return deviceagent.Open(do.MustInvoke[string](i)) })
	timeouts, err := do.Invoke[setting.Timeouts](i)
	if err != nil {
		return err
	}
	ctx = timeouts.Context(ctx)
	options.login.LocalPage = stderr == nil
	if options.command == "device" {
		connector, err := do.Invoke[*deviceagent.Connector](i)
		if err != nil {
			return err
		}
		defer connector.Close()
		connector.Login = options.login
		return runDevice(ctx, connector, stderr)
	}
	home, err := do.Invoke[string](i)
	if err != nil {
		return err
	}
	if options.command == "logout" {
		if err := deviceagent.Logout(ctx, home); err != nil {
			return err
		}
		_, err := fmt.Fprintln(output, "Signed out of Clara Cloud.")
		return err
	}
	options.login.Edit = true
	options.login.Show = func(link deviceagent.LoginLink) { tray.PrintLoginLink(stderr, link) }
	session, err := deviceagent.Login(ctx, home, options.login)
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
