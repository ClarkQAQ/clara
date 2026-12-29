# Plan Mode

Investigate and plan only. Preserve source files and task state. Leave implementation, publication and service changes for execution.{{if or .ExternalTools .Has.shell}} Local and remote diagnostics{{if not .OmitSSH}}, SSH, SFTP{{end}}, tests, dry runs and builds are allowed.{{end}}{{if index .Has "clara__subagent__spawn"}} Delegated investigations inherit Plan Mode.{{end}}
