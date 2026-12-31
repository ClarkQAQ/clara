// Package source discovers available account workspaces without opening connections.
package source

import (
	"context"
	"strings"

	"clara/internal/selected/chat/cloud/composer"
	"clara/internal/selected/devices/cloud"
	"clara/pkg/tool"
)

type source struct {
	Kind     string `json:"type"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	URI      string `json:"uri"`
	Read     bool   `json:"read"`
	Write    bool   `json:"write"`
	Shell    bool   `json:"shell"`
	Terminal bool   `json:"terminal"`
}

func List(devices *device.Service, account string, remote bool) tool.Tool {
	return tool.Func(tool.Definition{Name: "clara__source__list", Description: "List library, online devices, enabled remote hosts and containers without probing connectivity. Use the returned URI prefix for paths, shell cwd and transfers.", Effects: []tool.Effect{tool.EffectRead}, ParallelSafe: true, OutputSchema: tool.ResultSchema[[]source]()}, func(ctx context.Context, in struct {
		Query      string `json:"query,omitempty"`
		Type       string `json:"type,omitempty" enum:"library,device,ssh,container"`
		Capability string `json:"capability,omitempty" enum:"read,write,shell,terminal"`
	}) (tool.Result, error) {
		refs := []composer.Device{{Kind: "library", ID: "local", Name: "Library"}}
		if remote && devices != nil {
			available, err := devices.AvailableReferences(ctx, devices.DB.Client, account)
			if err != nil {
				return tool.Result{}, err
			}
			refs = append(refs, available...)
		}
		query := strings.ToLower(strings.TrimSpace(in.Query))
		out := []source{}
		for _, ref := range refs {
			kind := ref.Kind
			if kind == "desktop" {
				kind = "device"
			}
			if in.Type != "" && kind != in.Type || !strings.Contains(strings.ToLower(ref.Name+" "+ref.ID), query) {
				continue
			}
			uri := kind + "://" + ref.ID + "/"
			read := !ref.Unavailable
			write := read && !ref.ReadOnly
			exec := write && kind != "library"
			if kind == "library" {
				uri = "local:///"
			}
			if kind == "ssh" {
				uri = "sftp://" + ref.ID + "/"
			}
			if in.Capability == "read" && !read || in.Capability == "write" && !write ||
				(in.Capability == "shell" || in.Capability == "terminal") && !exec {
				continue
			}
			out = append(out, source{kind, ref.ID, ref.Name, uri, read, write, exec, exec})
		}
		return tool.JSONResult(out)
	})
}
