package agentfs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"path"
	"strings"

	"clara/internal/blob"
	"clara/pkg/model"
	"clara/pkg/tool"
	corefs "clara/pkg/tool/fs"
)

type libraryResult struct {
	ID        string `json:"id"`
	Path      string `json:"path"`
	Kind      string `json:"kind"`
	EntryKind string `json:"entry_kind"`
	SpaceID   string `json:"space_id,omitempty"`
	PageID    string `json:"page_id,omitempty"`
	URL       string `json:"url,omitempty"`
}

func (r libraryResult) result() (tool.Result, error) {
	r.Path = (Target{Scheme: "local", Path: r.Path}).String()
	data, err := json.Marshal(r)
	return tool.TextResult(string(data)), err
}

// WikiCreateResult also renders the receipt of an interrupted creation.
func WikiCreateResult(entry blob.LibraryEntry) (tool.Result, error) {
	r := libraryResult{ID: entry.ID, EntryKind: entry.Kind, Kind: "directory", SpaceID: entry.SpaceID, PageID: entry.PageID,
		Path: path.Join(WikiRoot, entry.SpaceID), URL: path.Join("/spaces", entry.SpaceID)}
	if entry.PageID != "" {
		r.Kind = "file"
		r.Path = path.Join(r.Path, "pages", entry.PageID, "page.md")
		r.URL = path.Join(r.URL, "pages", entry.PageID)
	}
	return r.result()
}

type libraryTool struct {
	tool.Tool
	plain tool.Tool
}

func (t libraryTool) Run(ctx context.Context, call model.ToolCall) (tool.Result, error) {
	var input struct{ Kind json.RawMessage }
	if json.Unmarshal([]byte(call.Input), &input) != nil || input.Kind == nil {
		return t.plain.Run(ctx, call)
	}
	var kind, expected string
	_ = json.Unmarshal(input.Kind, &kind)
	switch kind {
	case "space", "skill_pack", "sticker_pack":
		expected = "mkdir"
	case "skill", "page", "memory":
		expected = "write"
	case "sticker":
		expected = "copy"
	}
	if expected != "" && expected != t.Info().Name {
		return tool.ErrorResult(fmt.Sprintf("Use %s to create a %s.", expected, kind)), nil
	}
	return t.Tool.Run(ctx, call)
}

func (f *fileTools) Write() tool.Tool { return f.describePaths(f.write(f.Files.Write())) }
func (f *fileTools) Copy() tool.Tool  { return f.describePaths(f.copy(f.Files.Copy())) }

func (f *fileTools) mkdir(base tool.Tool) tool.Tool {
	type input struct {
		Path    string `json:"path" description:"Directory path. For a library kind, use an existing /mnt/space folder or the corresponding mount, followed by the display name."`
		Parents bool   `json:"parents,omitempty" description:"Create missing parents for ordinary directories."`
		Kind    string `json:"kind,omitempty" enum:"skill_pack,sticker_pack,space" description:"Create a library pack or knowledge space. Its returned path is under /mnt/skill-packs, /mnt/sticker-packs or /mnt/wiki."`
	}
	return libraryTool{plain: base, Tool: tool.Func(tool.Definition{Name: "mkdir", Description: "Create a directory in account storage. Use kind for library packs and knowledge spaces.", Effects: []tool.Effect{tool.EffectWrite}},
		func(ctx context.Context, in input) (tool.Result, error) {
			mount := map[string]string{"space": WikiRoot, "skill_pack": SkillPacksRoot, "sticker_pack": StickerPacksRoot}[in.Kind]
			folder, title, err := f.storage.libraryDestination(ctx, in.Path, mount)
			if err != nil {
				return tool.ErrorResult(err.Error()), nil
			}
			if in.Kind == "space" {
				return f.storage.createWiki(ctx, folder, "", title, "")
			}
			entry, err := f.storage.Store.CreateLibraryNode(ctx, f.storage.Account, in.Kind, title, folder)
			if err != nil {
				return tool.ErrorResult(err.Error()), nil
			}
			return libraryResult{ID: entry.ID, Path: path.Join(mount, entry.Path), Kind: "directory", EntryKind: entry.Kind}.result()
		})}
}

func (f *fileTools) write(base tool.Tool) tool.Tool {
	type input struct {
		Path    string `json:"path" description:"New file path. For page, use /mnt/wiki/<space_id>/pages/<display title>."`
		Content string `json:"content" description:"Complete file content, or Markdown body for a new page."`
		Kind    string `json:"kind,omitempty" enum:"skill,page,memory" description:"Create a skill at <pack>/<skill>/SKILL.md, a knowledge page, or a long-term memory .md in /mnt/index or an existing /mnt/space folder."`
	}
	return libraryTool{plain: base, Tool: tool.Func(tool.Definition{Name: "write", Description: base.Info().Description + " Use kind for library entries and follow the returned path.", Effects: []tool.Effect{tool.EffectWrite}},
		func(ctx context.Context, in input) (tool.Result, error) {
			if in.Kind == "page" {
				return f.storage.createPage(ctx, in.Path, in.Content)
			}
			var name string
			var err error
			if in.Kind == "memory" {
				folder, title, err := f.storage.libraryDestination(ctx, in.Path, IndexRoot)
				if err != nil {
					return tool.ErrorResult(err.Error()), nil
				}
				if _, err := blob.CleanIndexDocumentPath("/" + title); err != nil {
					return tool.ErrorResult("Use a .md file name for a long-term memory."), nil
				}
				ctx, err = f.storage.Store.LibraryLocation(ctx, f.storage.Account, folder)
				if err != nil {
					return tool.ErrorResult(err.Error()), nil
				}
				name = path.Join(IndexRoot, title)
			} else {
				name, err = f.storage.packMember(ctx, in.Path, blob.SkillPacks)
				if err != nil {
					return tool.ErrorResult(err.Error()), nil
				}
			}
			return f.storage.writeLibraryFile(ctx, base, in.Kind, name, in.Content)
		})}
}

func (f *fileTools) copy(base tool.Tool) tool.Tool {
	type input struct {
		From string `json:"from" description:"Source path."`
		To   string `json:"to" description:"Destination path."`
		Kind string `json:"kind,omitempty" enum:"sticker" description:"Copy one image into an existing sticker pack under /mnt/sticker-packs or /mnt/shared."`
	}
	return libraryTool{plain: base, Tool: tool.Func(tool.Definition{Name: "copy", Description: base.Info().Description + " Use kind=sticker to add one sticker.", Effects: []tool.Effect{tool.EffectRead, tool.EffectWrite}},
		func(ctx context.Context, in input) (tool.Result, error) {
			name, err := f.storage.packMember(ctx, in.To, blob.StickerPacks)
			if err != nil {
				return tool.ErrorResult(err.Error()), nil
			}
			source, err := f.storage.ResolvePath(in.From)
			if err != nil {
				return tool.ErrorResult(err.Error()), nil
			}
			if err := corefs.New(f.storage).CopyFile(ctx, source, f.storage.accountPath(name)); err != nil {
				return tool.ErrorResult(err.Error()), nil
			}
			return f.storage.createdFile(ctx, in.Kind, name)
		})}
}

func (f Files) libraryPath(raw, example string) (string, error) {
	target, err := resolveMount(raw, f.cwd(), f.LocalRoot)
	if err != nil || raw == "" || target.Scheme != "local" || !pathIn(target.Path, MountRoot) {
		return "", fmt.Errorf("library creation requires a local library destination such as %s", example)
	}
	// Directory references lose their final component during path normalization.
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return "", err
		}
		raw = u.Path
	}
	if leaf := path.Base(raw); leaf == "." || leaf == ".." {
		return "", fmt.Errorf("specify a new entry name as in %s", example)
	}
	return target.Path, nil
}

func (f Files) libraryDestination(ctx context.Context, raw, mount string) (folderID, title string, err error) {
	name, err := f.libraryPath(raw, mount+"/<name>")
	if err != nil {
		return "", "", err
	}
	if _, err := f.namespace().lookup(mount); err != nil {
		return "", "", fmt.Errorf("the %s mount is unavailable in this workspace", mount)
	}
	dir, title := path.Dir(name), path.Base(name)
	if dir == mount {
		return "root", title, nil
	}
	physical, ok := StoragePath(f.LocalRoot, dir)
	if !ok {
		return "", "", fmt.Errorf("use an existing folder under %s or the root of %s", SpaceRoot, mount)
	}
	if physical == "/" {
		return "root", title, nil
	}
	folder, err := f.Store.LocateLibraryEntry(ctx, f.Account, blob.LibraryLocator{Path: physical})
	if errors.Is(err, fs.ErrNotExist) {
		return "", "", fmt.Errorf("library folder %s not found. Create it with mkdir first", dir)
	}
	if err != nil {
		return "", "", err
	}
	if folder.Kind != "folder" {
		return "", "", fmt.Errorf("%s is not a library folder", dir)
	}
	return folder.ID, title, nil
}

func (f Files) createPage(ctx context.Context, raw, content string) (tool.Result, error) {
	const example = WikiRoot + "/<space_id>/pages/<title>"
	name, err := f.libraryPath(raw, example)
	if err != nil {
		return tool.ErrorResult(err.Error()), nil
	}
	tail, ok := strings.CutPrefix(name, WikiRoot+"/")
	parts := strings.Split(tail, "/")
	if !ok || len(parts) != 3 || parts[1] != "pages" {
		return tool.ErrorResult("Use " + example + " to create a page in an existing space."), nil
	}
	return f.createWiki(ctx, "", parts[0], parts[2], content)
}

func (f Files) createWiki(ctx context.Context, folder, space, title, content string) (tool.Result, error) {
	if f.Wiki == nil {
		return tool.ErrorResult("Knowledge spaces are unavailable in this workspace."), nil
	}
	entry, err := f.Wiki.StorageCreate(ctx, f.Account, OperationID(ctx), folder, space, title, content)
	if err != nil {
		if space != "" && errors.Is(err, fs.ErrNotExist) {
			return tool.ErrorResult("Space not found. Use search with kind=space or create it with mkdir and kind=space first."), nil
		}
		return tool.ErrorResult(err.Error()), nil
	}
	return WikiCreateResult(entry)
}

func (f Files) packMember(ctx context.Context, raw string, scope blob.Scope) (string, error) {
	mount, suffix := StickerPacksRoot, "/<image>"
	if scope == blob.SkillPacks {
		mount, suffix = SkillPacksRoot, "/<skill>/SKILL.md"
	}
	example := mount + "/<pack>" + suffix
	name, err := f.libraryPath(raw, example)
	if err != nil {
		return "", err
	}
	location, err := f.namespace().lookup(name)
	layout := fmt.Errorf("use %s or an editable shared %s with the same layout", example, scope)
	if err != nil || location.share == "" && location.scope != scope {
		return "", layout
	}
	relative := strings.TrimPrefix(location.physical, "/")
	var pack string
	if location.share == "" {
		pack, relative, _ = strings.Cut(relative, "/")
	}
	if relative == "" || scope == blob.SkillPacks && (strings.Count(relative, "/") != 1 || path.Base(relative) != "SKILL.md") {
		return "", layout
	}
	if location.share != "" {
		shared, err := f.Store.GetPack(ctx, f.Account, location.share)
		if errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("shared %s not found. Use search with kind=%s to find a pack", scope, scope)
		}
		if err != nil {
			return "", err
		}
		if shared.Kind != scope {
			return "", fmt.Errorf("the shared pack must be a %s", scope)
		}
	} else {
		_, err := f.namespace().Stat(ctx, path.Join(mount, pack))
		if errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("pack %s not found. Create it with mkdir and kind=%s first", pack, scope)
		}
		if err != nil {
			return "", err
		}
	}
	return name, nil
}

func (f Files) writeLibraryFile(ctx context.Context, base tool.Tool, kind, name, content string) (tool.Result, error) {
	input, err := json.Marshal(map[string]string{"path": (Target{Scheme: "local", Path: name}).String(), "content": content})
	if err != nil {
		return tool.Result{}, err
	}
	result, err := base.Run(ctx, model.ToolCall{Input: string(input)})
	if err != nil {
		return tool.ErrorResult(err.Error()), nil
	}
	if result.IsError {
		return result, nil
	}
	return f.createdFile(ctx, kind, name)
}

func (f Files) createdFile(ctx context.Context, kind, name string) (tool.Result, error) {
	fileKind := "file"
	if kind == "skill" {
		name, fileKind = path.Dir(name), "directory"
	}
	entry, err := f.namespace().Stat(ctx, name)
	if err != nil {
		return tool.ErrorResult(err.Error()), nil
	}
	return libraryResult{ID: entry.ID, Path: name, Kind: fileKind, EntryKind: kind}.result()
}
