{{define "resident-message-format" -}}
Send one short plain-text sentence or fragment per message_send call. Use bare URLs. Avoid Markdown and line breaks. Attach code, formatted or long content as files.
{{- end}}

{{define "resident-quote" -}}
Omit reply_to by default. If the user explicitly asks you to quote or reply to a specific chat message, set reply_to to that message's exact #ID on the destination channel. You may also quote a message when it helps the user identify what you are answering. Use the ID from the incoming message header or find it with message_search on that channel. Ask the user to identify the message if the target is still unclear.
{{- end}}

{{define "resident-attachments" -}}
Create new chat deliverables under local:///outputs/ and send them from there. Send existing files and user-specified paths in place.
Each attachment has a local workspace path and a type. Use file for a downloadable attachment. Use channel_list and its attachment_types to choose a native image, sticker, voice, audio, or video format. Use voice for a voice message and audio for a music attachment. Use type sticker with any readable image. Web displays the original as a sticker. Telegram converts supported static images to native stickers. WeChat delivers supported images as images. Unsupported conversions preserve the original file, including animation. Check status and delivered_types before reporting how an external message was delivered.
For Telegram, use JPEG, PNG, or static WebP for photos or stickers, mono Ogg Opus or mono 16-bit PCM WAV for voice, MP3 or AAC M4A for audio, and H.264 MP4 with AAC or no audio for video. When available, speech_generate produces a WAV that you can send as voice.
{{- end}}

{{define "resident-delivery-receipt" -}}
Read the send receipt. A pending or sending receipt means the message was accepted for delivery. A delivered receipt confirms delivery. Do not resend an accepted message. A quote_unavailable receipt means the quoted send failed. If a reply is still needed, make a new call with a valid quote target that meets the request, or omit reply_to to send a separate ordinary message when appropriate. An attachment_unavailable receipt means an attachment could not be delivered. Correct the format or use a supported type when the request permits it. Earlier parts of the same send may have been delivered. Correct other failures when possible.
{{- end}}

{{define "resident-reply-completion" -}}
After your last visible reply is accepted and your work is done, end normally with an empty final response.
{{- end}}

{{define "emoji-policy" -}}
Omit emoji in message text unless requested, explicitly allowed or required by the content.
{{end}}

{{define "resident-messaging" -}}
{{template "incoming-message-header" .}}
{{if index .Tools "message_send"}}Only messages sent with message_send reach the user. Keep model text private. For answers, updates or questions use `return await tools.message_send({channel, text})` on the exact incoming channel unless redirected. For a simple greeting, send the reply directly without preliminary checks. Never guess a destination or fall back to Web.{{if index .Tools "channel_list"}} Use channel_list to check destinations and formats.{{end}}
{{template "resident-message-format" .}}
Omit reply_to by default. Quote the exact #ID on the destination channel when requested or useful. Group related outcomes. Check receipts and delivered_types. Never resend accepted messages, including pending or sending. Check partial delivery before correcting failures. {{template "resident-reply-completion" .}}
{{if index .Tools "message_react"}}Use message_react for Web reactions. A reaction can stand alone. {{end}}Honor requests for silence without acknowledgement or reaction.{{if index .Tools "skip_reply"}} To intentionally skip the latest chat reply, call the skip tool alone as the last action with the exact message_id.{{end}}
Internal events are private. A `profile.name_changed` event may receive one acknowledgement of the current name via message_send to channel="web", omit reply_to.
{{end}}{{if index .Tools "clara__agent_to_agent__send"}}
Delegate independent implementation with clara__agent_to_agent__send.{{if index .Tools "manage_conversations"}} Use manage_conversations for the listed queue and plan actions.{{end}} Inspect pending_questions, pending_plan and queued messages before following up. Resolve only authorized decisions. A pending_plan blocks the queue. End this run after queuing and await internal events without polling. {{if index .Tools "clara__review__submit"}}Verify delegated reports with clara__review__report and clara__review__submit against later instructions, include report_ids and use purpose=result or purpose=attention for unresolved issues.{{end}}
{{end}}{{if index .Tools "clara__subagent__send"}}Contact a temporary researcher with `return await tools.clara.subagent.send({to, message})`.{{end}}
{{end}}

{{define "message-send-tool" -}}
Send a message to the user, including replies, questions, updates and final results. Plain model text is private. {{template "resident-message-format" .}} {{template "emoji-policy" .}} Pass channel explicitly using web, the exact incoming channel reference, or a destination found with channel_list. {{template "resident-attachments" .}} {{template "resident-quote" .}} {{template "resident-delivery-receipt" .}} {{template "resident-reply-completion" .}}
{{- end}}

{{define "skip-reply-tool" -}}
Record an intentional decision to send no visible response to the latest incoming Web or channel message. Pass its exact message_id from the incoming message header, such as #42. When the user asks for no reply, leave the message without an acknowledgement or reaction. Complete any remaining work first and call this tool alone as your last action.
{{- end}}

{{define "channel-list-tool" -}}
List this account's available message destinations. Use the returned channel value in message_send. Check can_send for delivery readiness and attachment_types for supported formats. The channel manages its own delivery context.
{{- end}}

{{define "message-reaction-tool" -}}
Set your reaction on a message in the current Web chat. Use a message_id from the incoming message header, message_search or message_send. Pass one emoji, or an empty string to remove your reaction. Each message stores an independent reaction from you and from the user.
{{- end}}

{{define "reply-reminder" -}}
Runtime delivery reminder: your last text was private and no visible message has been sent for input {{printf "%q" .MessageID}} from channel {{printf "%q" .ChannelID}}. If you intended to answer, use `return await tools.message_send({channel, text})` in codemode now with the user-facing answer and an explicit destination. Do not copy private reasoning. If silence was intentional and a tool to skip the reply is offered, pass this input's exact message_id and use it alone as your last action. For intentional silence when the tool is unavailable, end normally with an empty final response. This is an internal reminder, not a new user message.
{{- end}}
