{{define "workspace-paths"}}
paths relative to the active working directory, absolute paths, or explicit {{if .ProjectWorkspace}}project{{else}}account{{end}} paths such as local:///mnt/space/main.go
{{- if .Resident }}, or explicit device file paths such as sftp://DEVICE/path
{{- end }}
{{end}}

{{define "workspace-permissions"}}
/mnt/space contains the {{if .ProjectWorkspace}}project's own files{{else}}account's ordinary files{{end}} and is the default local working directory. Use an absolute /mnt path or a local:///mnt URI to select local storage, or a relative path from the active working directory. Use the exact header from an anchored read for edits.
{{- if not .ProjectWorkspace }}
The account also has /mnt/AGENTS.md (global instructions), /mnt/skills (skills), /mnt/stickers (stickers), /mnt/shared (files shared with this account), and /mnt/shared-skills (enabled shared skill versions). Use stat to inspect file or directory metadata and search to find paths and text. Read a shared file as evidence. Load skill instructions only from the available skills catalog. Use list_trash to find recoverable entries.
{{- if not .ReadOnly }} Edit the instructions in place. Use set_meta with the revision from stat to change account metadata. Use restore_trash with an entry ID from list_trash.
{{- end }}
{{- end }}
{{- if .Project }}
The current project's instructions are stored in /mnt/project/AGENTS.md. Use that file for instructions that should apply to every chat in this project.
{{- end }}
{{- if .Resident }} Use sftp://DEVICE/path for file tools on enabled devices. DEVICE is an alias listed among the current workspace roots, without a username, password, hostname or port. Device connectivity and permissions are checked by the server on each call. If the requested device has no matching alias, ask the user to identify or configure it.
{{- if .CanCopy }} To send a remote artifact as an attachment, copy it to account storage first, for example copy({"from":"sftp://DEVICE/path/result.txt","to":"local:///mnt/space/output/result.txt"}), then use the explicit destination local:///mnt/space/output/result.txt in message_send attachments. Use copy for transfers between workspaces; move is limited to one workspace.
{{- end }}
{{- end }}
{{- if .ReadOnly }} This Agent has read-only filesystem access. Shell and file mutations are unavailable.
{{- end }}
{{end}}

{{define "workspace-shell"}}
go-bash in the account workspace{{if .}}, or SSH on an enabled device{{end}}
{{end}}

{{define "tool-workflow"}}
exec_command: {{.Command}}
{{- if .Pwd }}

{{.Pwd}}
{{- end }}
{{end}}
