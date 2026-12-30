{{define "workspace-paths"}}
relative to cwd or explicit, e.g. local://{{.WorkspacePath}}/main.go{{if .Remote}}, device://ID/path, container://ID/path{{if .SSH}} or sftp://DEVICE/path{{end}}{{end}}
{{end}}

{{define "workspace-permissions"}}
Account files live under /mnt, shared items under /shared. Relative paths use cwd. Use local:///mnt for local files{{if .ProjectWorkspace}}. Only {{.WorkspacePath}} is writable among account folders{{end}}.{{if .ReadOnly}} This Agent has read-only filesystem access.{{end}}
{{- if .Project}} Project rules live in {{.WorkspacePath}}/AGENTS.md.{{end}}
{{- if or .Read (index .Tools "view")}}
Inspect attachments at their exact paths.{{if index .Tools "view"}} Use `view` for images.{{end}}{{if index .Tools "clara__library__list"}} Browse published attachments in /files.{{end}} Report material gaps, cause and continuation.
{{- end}}
{{- if .Search}}
Use clara__library__list for directories, file patterns and metadata. Continue metadata searches with next_cursor as cursor. Continue directory and pattern results with offset.{{if and .Personalized .Read}} Load skills only from the catalog or type="skill" results.{{end}}
{{- end}}
{{- if index .Tools "clara__library__search"}}
Use clara__library__search to find literal text in files. Continue with offset and the same filters.
{{- end}}
{{- if .Remote}}
Use listed device IDs and homes, including Windows drives.{{if .SSH}} Use sftp://DEVICE/path with a listed SSH alias.{{end}}{{if or (index .Tools "shell") (index .Tools "clara__terminal__open")}} Commands and terminals require a listed remote host. With no remote hosts, use file tools on local paths.{{end}} Verify uncertain outcomes before retrying.
{{- end}}
{{end}}

{{define "library-creation" -}}
Use OKF YAML frontmatter with a title matching the filename stem. Skills use <skill>/SKILL.md with type: skill and title matching the folder.{{if .MemoryFiles}} Topical notes use <title>.md with type: memory.{{end}}
{{- end}}

{{define "workspace-updates"}}
{{template "library-creation" .}}
{{if .Resident}}Use clara__message__send with file attachments for channel delivery.{{else}}Deliver files with Markdown links, e.g. [Download](local:///outputs/result.txt). Use exact paths and URL-encode spaces.{{end}}
{{if index .Tools "clara__transfer__copy"}}Copy remote deliverables into local:///outputs/ with clara__transfer__copy before linking them.{{end}}
{{end}}

{{define "tool-workflow"}}
{{if and (index .Tools "read") (not (index .Tools "shell"))}}Continue saved output via `return await tools.read({ref, byte_offset})` with the byte offset. Do not replay effects to recover output.{{end}}
{{if index .Tools "clara__source__list"}}Use clara__source__list to find sources.{{if index .Tools "shell"}} Pass a remote URI as shell cwd for one command.{{end}}{{end}}
{{end}}
