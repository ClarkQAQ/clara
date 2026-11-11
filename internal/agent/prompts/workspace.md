{{define "workspace-paths"}}
paths relative to the active working directory, paths starting at the active workspace root, or explicit {{if .ProjectWorkspace}}project{{else}}account{{end}} paths such as local:///main.go
{{- if .Resident }}, or explicit device file paths such as sftp://DEVICE/path
{{- end }}
{{end}}

{{define "workspace-permissions"}}
local:/// is virtual server-side storage scoped to this {{if .ProjectWorkspace}}project{{else}}account{{end}}. File paths without a scheme use the active workspace. Relative paths start at its working directory and paths starting with / use its root. Use local:///path to explicitly select {{if .ProjectWorkspace}}project{{else}}account{{end}} storage. Use the exact header from an anchored read for edits.
{{- if .Resident }} Use sftp://DEVICE/path for file tools on enabled devices. DEVICE is an alias listed among the current workspace roots, without a username, password, hostname or port. Device connectivity and permissions are checked by the server on each call. If the requested device has no matching alias, ask the user to identify or configure it.
{{- if .CanCopy }} To send a remote artifact as an attachment, copy it to account storage first, for example copy({"from":"sftp://DEVICE/path/result.txt","to":"local:///output/result.txt"}), then use the explicit destination local:///output/result.txt in message_send attachments. Use copy for transfers between workspaces; move is limited to one workspace.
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
