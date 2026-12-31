package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"

	"clara/internal/selected/settings/code"
	"clara/internal/selected/terminal/code"
	"golang.org/x/term"
)

func runCatalog(ctx context.Context, ui terminal.Options, r *terminal.CatalogRequest, stderr io.Writer) error {
	catalog, err := ui.Host.Config.OpenCatalog(ctx, r.Project)
	if err != nil {
		return err
	}
	config := catalog.Config
	interactive := term.IsTerminal(int(ui.Input.Fd())) && term.IsTerminal(int(ui.Output.Fd())) && os.Getenv("TERM") != "dumb"
	if r.Action == "" && !interactive {
		r.Action = "list"
	}
	if r.Kind == "model" && r.Provider == "" && r.Action != "" && r.Action != "list" {
		r.Provider = config.ModelProvider
	}
	if interactive && (r.Action == "" || r.Action == "fetch" || r.Action == "remove" && !r.Yes && r.Replacement == "" ||
		r.Action != "list" && (r.Provider == "" || r.Kind == "model" && r.Model == "") ||
		r.Kind == "provider" && r.Action == "add" && r.Fields["base_url"] == nil ||
		r.Action == "edit" && len(r.Profile)+len(r.Fields) == 0 && r.APIKey == nil ||
		catalog.FirstModel() && len(r.Models) > 1 && r.Default == "") {
		ui.Catalog = r
		return runTerminal(ctx, ui)
	}
	if r.Action == "list" || r.Action == "show" {
		if r.Action == "show" && (r.Provider == "" || r.Kind == "model" && r.Model == "") {
			return errors.New("show requires an ID")
		}
		if config.CloudProvider != "" && (r.Provider == "" || r.Provider == config.CloudProvider) {
			config, err = config.RefreshCloud(ctx)
			if err != nil {
				return err
			}
			if config.CloudError != nil {
				if r.Provider == config.CloudProvider && r.Kind == "model" {
					return config.CloudError
				}
				fmt.Fprintln(stderr, config.CloudError)
			}
		}
		return printCatalog(ui.Output, config, r)
	}
	if r.Provider == "" {
		return errors.New("specify a provider ID or use --provider ID")
	}
	if r.Provider == config.CloudProvider {
		return errors.New("the Clara Cloud catalog is read-only")
	}
	if r.Action == "fetch" {
		p, err := catalog.DiscoveryProvider(r.Provider)
		if err != nil {
			return err
		}
		ids, err := p.FetchModels(ctx)
		if err != nil {
			return err
		}
		for _, candidate := range ids {
			if candidate.Configured {
				continue
			}
			if _, err := fmt.Fprintln(ui.Output, candidate.ID); err != nil {
				return err
			}
		}
		return nil
	}
	if r.Kind == "model" && r.Model == "" {
		return errors.New("specify a model alias")
	}
	if r.Action == "edit" && len(r.Profile)+len(r.Fields) == 0 && r.APIKey == nil {
		return errors.New("specify at least one field to edit")
	}
	if err := catalog.Apply(ctx, r.CatalogChange); err != nil {
		return err
	}
	if catalog.RestoresGlobal(r.CatalogChange) {
		_, err = fmt.Fprintln(ui.Output, "Restored global "+r.Kind)
	}
	return err
}

func printCatalog(out io.Writer, config setting.Config, r *terminal.CatalogRequest) error {
	if _, ok := config.Providers[r.Provider]; r.Provider != "" && !ok {
		return fmt.Errorf("provider %q is not configured", r.Provider)
	}
	for _, id := range slices.Sorted(maps.Keys(config.Providers)) {
		if r.Provider != "" && id != r.Provider {
			continue
		}
		p := config.Providers[id]
		source := "local"
		if id == config.CloudProvider {
			source = "Cloud (read-only)"
		}
		if r.Kind == "provider" {
			if _, err := fmt.Fprintf(out, "%s\t%s\t%s\t%s\t%s\t%d models\n", id, p.Name, source, cmp.Or(p.WireAPI, "responses"), p.BaseURL, len(p.Models)); err != nil {
				return err
			}
			if r.Action == "list" {
				continue
			}
		}
		if _, ok := p.Models[r.Model]; r.Model != "" && !ok {
			return fmt.Errorf("model %q is not configured", r.Model)
		}
		for _, alias := range slices.Sorted(maps.Keys(p.Models)) {
			if r.Model != "" && alias != r.Model {
				continue
			}
			m := p.Models[alias]
			detail := ""
			if id == config.ModelProvider && alias == config.DefaultModel {
				detail = "\tdefault"
			}
			if r.Action == "show" {
				detail += fmt.Sprintf("\tcontext_window=%d\tmax_output_tokens=%d", m.ContextWindow, m.MaxOutputTokens)
			}
			if _, err := fmt.Fprintf(out, "%s\t%s\t%s\t%s%s\n", id, alias, cmp.Or(m.ID, alias), m.DisplayName, detail); err != nil {
				return err
			}
		}
	}
	return nil
}
