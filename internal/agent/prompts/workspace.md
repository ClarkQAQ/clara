{{define "workspace-paths"}}
paths relative to the active working directory, absolute paths, or explicit {{if .ProjectWorkspace}}project{{else}}account{{end}} paths such as local:///mnt/space/main.go
{{- if .Remote }}, or explicit device file paths such as sftp://DEVICE/path
{{- end }}
{{end}}

{{define "workspace-permissions"}}
/mnt/space contains the {{if .ProjectWorkspace}}selected project folder{{else}}account's ordinary files{{end}} and is the default local working directory. Use an absolute /mnt path or a local:///mnt URI to select local storage, or a relative path from the active working directory. Use the exact header from an anchored read for edits.
{{- if .ProjectWorkspace }} Use /mnt/account to browse or read the rest of the account's file library. Use /mnt/space for project changes.{{end}}
Use /mnt/files to browse or search published chat attachments. Open an attachment by its path, including a path found through message_search. List a folder attachment by its path and read files under it as needed. Use image_view to see an image when the tool is available.
The account also has {{if .Personalized}}/mnt/AGENTS.md ({{if .Resident}}the personal Agent's account-level instructions{{else}}global instructions{{end}}), {{end}}/mnt/skill-packs, /mnt/sticker-packs, and /mnt/shared (accepted shared files and packs). Use stat to inspect file or directory metadata. Use search to find paths, metadata, and indexed text. The optional kind narrows results to memory, skill, skill_pack, sticker, sticker_pack, space, or page. {{if .Personalized}}Load skill instructions only from the available skills catalog.{{else}}Use skill references selected by the user for the current task.{{end}} Read other shared files as evidence.
{{- if not .ReadOnly }} {{if .Personalized}}Edit the instructions in place. {{end}}Use set_meta with the revision from stat to change account metadata. Use list_trash to find recoverable entries and restore_trash with the returned entry ID to recover them.
{{- end }}
{{- if .Project }}
The current project's instructions are stored in /mnt/project/AGENTS.md. Use that file for instructions that should apply to every chat in this project.
{{- end }}
{{- if .Remote }} Use sftp://DEVICE/path for file tools on enabled devices. DEVICE is an alias listed among the current workspace roots, without a username, password, hostname or port. Device connectivity and permissions are checked by the server on each call.
{{- if .Plan }} Planning reads over SFTP require a saved host fingerprint for the target and each jump host. If the requested connection is missing a fingerprint, ask the user to test the connection in Settings.
{{- else }} If the requested device has no matching alias, ask the user to identify or configure it.
{{- end }}
{{- if .CanCopy }} To send a remote artifact as an attachment, copy it into the local workspace, for example copy({"from":"sftp://DEVICE/path/result.txt","to":"local:///mnt/space/output/result.txt"}), then use the explicit destination local:///mnt/space/output/result.txt in {{if .Resident}}message_send attachments with type file{{else}}file_send{{end}}. Use copy for transfers between workspaces; move is limited to one workspace.
{{- end }}
{{- end }}
{{- if .ReadOnly }} This Agent has read-only filesystem access. Shell and file mutations are unavailable.
{{- end }}
{{end}}

{{define "workspace-shell"}}
go-bash in the {{if .ProjectWorkspace}}project{{else}}account{{end}} workspace{{if .HasDevices}}, or SSH on an enabled device{{end}}
{{end}}

{{define "tool-workflow"}}
exec_command: {{.Command}}
{{- if .Pwd }}

{{.Pwd}}
{{- end }}
{{end}}
