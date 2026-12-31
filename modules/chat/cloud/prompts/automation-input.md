{{define "automation-input"}}
New inbox message.
{{end}}

{{define "tool-clara__inbox__read"}}
Read an inbox message. Pass the notification header's inbox_message_id as
message_id. Returns a JSON string with the configured task, source and complete
stored message. Use text(result) to preserve the original number literals.
A successful read marks the message as read.
{{end}}
