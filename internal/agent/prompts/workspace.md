{{define "workspace-paths"}}
relative to cwd or explicit, e.g. local://{{.WorkspacePath}}/main.go{{if .Remote}}, device://ID/path{{if .SSH}} or sftp://DEVICE/path{{end}}{{end}}
{{end}}

{{define "workspace-permissions"}}
Account files live under /mnt, shared items under /shared. Relative paths use cwd. Use local:///mnt for local files{{if .ProjectWorkspace}}. Only {{.WorkspacePath}} is writable among account folders{{end}}.{{if .ReadOnly}} This Agent has read-only filesystem access.{{end}}
{{- if .Project}} Project rules live in {{.WorkspacePath}}/AGENTS.md.{{end}}
{{- if or .Read (index .Tools "view")}}
Inspect attachments at their exact paths.{{if index .Tools "view"}} Use `view` for images.{{end}}{{if index .Tools "list"}} Browse published attachments in /files.{{end}} Report material gaps, cause and continuation.
{{- end}}
{{- if .Search}}
Search finds metadata. Reuse filters with next_cursor.{{if .Personalized}} Load skills only from the catalog or type="skill" results.{{end}}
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
{{if or (index .Tools "file_send") (index .Tools "message_send")}}Stage new attachments at local:///outputs/<filename>. Sending consumes that path. Send existing or explicitly saved files in place.{{if index .Tools "file_send"}} Prefer file_send. Reuse the exact Markdown link returned this turn.{{end}}
{{- if and .Remote (index .Tools "copy")}} For remote attachments, `return await tools.copy({"from":"device://ID/path/result.txt","to":"local:///outputs/result.txt"})` then use local:///outputs/result.txt in {{if .Resident}}message_send attachments{{else}}file_send{{end}}.{{end}}{{end}}
{{end}}

{{define "tool-workflow"}}
{{if and (index .Tools "read_output") (not (index .Tools "shell"))}}Continue saved output via `return await tools.read_output({ref, offset})` with the byte offset. Do not replay effects to recover output.{{end}}
{{if index .Tools "pwd"}}Use `return await tools.pwd({})` to inspect cwd. Pass path to change it{{if .Remote}} (device://ID/path{{if .SSH}}, sftp://DEVICE/path{{end}}, or local:///mnt){{end}}.{{end}}
{{end}}
