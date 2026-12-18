{{define "automation-input"}}
New inbox message: {{.}}
{{end}}

{{define "tool-inbox_read"}}
Read an inbox message by the ID in its notification. Returns the configured task,
source and complete stored message. A successful read marks the message as read.
{{end}}
