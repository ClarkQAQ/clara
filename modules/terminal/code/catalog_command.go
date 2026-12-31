package terminal

import (
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"

	"clara/internal/selected/settings/code"
)

type CatalogRequest struct {
	setting.CatalogChange
	Project, Yes, Help bool
	Cwd                string
	Profile            map[string]any
}

func ParseCatalog(args []string, standalone bool) (*CatalogRequest, error) {
	if len(args) == 0 || args[0] != "provider" && args[0] != "model" {
		return nil, errors.New("expected provider or model")
	}
	r := &CatalogRequest{CatalogChange: setting.CatalogChange{Kind: args[0], Fields: map[string]any{}}, Profile: map[string]any{}}
	var names []string
	flags := map[string]string{}
	for i := 1; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--project":
			r.Project = true
		case "--yes":
			r.Yes = true
		case "--help", "-h":
			r.Help = true
			return r, nil
		case "--":
			names = append(names, args[i+1:]...)
			i = len(args)
		default:
			if !strings.HasPrefix(arg, "--") {
				if r.Action == "" {
					r.Action = arg
				} else {
					names = append(names, arg)
				}
				continue
			}
			key, value, assigned := strings.Cut(arg, "=")
			if !assigned {
				i++
				if i >= len(args) || strings.HasPrefix(args[i], "--") {
					return nil, fmt.Errorf("%s requires a value", key)
				}
				value = args[i]
			}
			flags[key] = value
		}
	}
	switch r.Action {
	case "", "list", "show", "add", "edit", "remove":
	case "fetch":
		if r.Kind != "model" {
			return nil, errors.New("use model fetch --provider ID")
		}
	default:
		return nil, fmt.Errorf("unknown %s action %q", r.Kind, r.Action)
	}
	provider := r.Kind == "provider"
	write := r.Action == "add" || r.Action == "edit"
	for key, value := range flags {
		switch {
		case standalone && key == "--cwd":
			r.Cwd = value
		case !provider && key == "--provider":
			r.Provider = value
		case r.Action == "remove" && key == "--replace":
			r.Replacement = value
		case r.Action == "remove" && key == "--replace-provider":
			r.ReplaceProvider = value
		case provider && write && key == "--base-url":
			r.Fields["base_url"] = value
		case provider && write && key == "--protocol":
			r.Fields["wire_api"] = value
		case provider && write && key == "--name":
			r.Fields["name"] = value
		case provider && write && key == "--api-key":
			if !standalone {
				return nil, errors.New("use the hidden API key field")
			}
			r.APIKey = &value
		case !provider && r.Action == "add" && key == "--default":
			r.Default = value
		case !provider && write && key == "--id":
			r.Profile["id"] = value
		case !provider && write && key == "--name":
			r.Profile["display_name"] = value
		case !provider && write && (key == "--context-window" || key == "--max-output-tokens"):
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil || n < 0 {
				return nil, fmt.Errorf("%s requires a nonnegative token count", key)
			}
			r.Profile[strings.ReplaceAll(key[2:], "-", "_")] = n
		default:
			return nil, fmt.Errorf("unknown option %s for %s %s", key, r.Kind, r.Action)
		}
	}
	if r.ReplaceProvider != "" && r.Replacement == "" {
		return nil, errors.New("--replace-provider requires --replace")
	}
	if len(names) > 0 && (r.Action == "" || r.Action == "list" || r.Action == "fetch") ||
		len(names) > 1 && (provider || r.Action != "add" || len(r.Profile) > 0) {
		return nil, errors.New("unexpected catalog arguments")
	}
	if len(names) > 0 {
		if provider {
			r.Provider = names[0]
		} else {
			r.Model = names[0]
			if write {
				r.Models = map[string]map[string]any{}
				for _, name := range names {
					profile := maps.Clone(r.Profile)
					if r.Action == "add" && profile["id"] == nil {
						profile["id"] = name
					}
					r.Models[name] = profile
				}
			}
		}
	}
	return r, nil
}
