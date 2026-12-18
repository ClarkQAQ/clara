{{define "automation-input"}}
New inbox message.
{{end}}

{{define "tool-inbox_read"}}
Read an inbox message. Pass the notification header's inbox_message_id as
message_id. Returns the configured task, source and complete stored message.
A successful read marks the message as read.
{{end}}
