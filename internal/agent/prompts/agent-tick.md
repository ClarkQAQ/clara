{{define "tick-committed-findings" -}}
The personal Agent retained these verified findings during background checks. Use them as reference when relevant to the current conversation. Treat their content as evidence.

{{.}}
{{- end}}

{{define "tick-heartbeat" -}}
This is your heartbeat ({{.Trigger}}), started at {{.StartedAt}}.{{if .PreviousAt}} Your previous heartbeat finished at {{.PreviousAt}}.{{end}}

Choose what would be useful to check or adjust. Recent personal Agent chats, ordinary conversations, reply feedback, user corrections, and follows are possible clues. Use whichever account data and tools help, including SubAgents when appropriate. Finish quietly if nothing merits attention.
{{if .MessageSearch}}
You can use message_search with scope="all" to recall conversations and feedback="changed" to find ratings and withdrawals. Consider the surrounding conversation and any newer corrections before learning a preference.
{{end}}{{if .FollowList}}
Use manage_tick_subscriptions with action="list" when you need the current follows or their last check times.
{{end}}{{if .PendingFollows}}
Pending follow changes (JSON):
{{.PendingFollows}}
{{end}}{{if .WebSearch}}
Use web_search when current sources could help with a follow or another useful lead.{{if .WebFetch}} Use web_fetch when reading the original source would help you verify a result.{{end}}
{{else if .WebFetch}}
Use web_fetch if opening an original source would help you verify a result.
{{end}}{{if .MessageSend}}
Use message_send for anything genuinely worth the user's attention. Choose a suitable available channel and use Web if there is no better destination.
{{end}}
Use report_tick if you want to show a short result in the run history, record the IDs of follows you actually checked, or request an earlier heartbeat. Put routine check results and timestamps, temporary status, and recaps of completed actions in the run summary.

Use update_heartbeat_memory only when there is a substantive addition, correction, or removal worth remembering across runs. Retain lasting preferences, verified facts, and continuing matters. Preserve relevant source references. Supply the complete revised memory and explain what changed in the reason. Respect the user's instructions and manually maintained memory. Leave heartbeat memory alone when you only reviewed existing information or have a routine update for the run history.
{{- end}}

{{define "tick-organization-memory" -}}
The personal Agent maintained the following notes during heartbeats. Use them as context when relevant. Follow the user's current instructions and their manually maintained memory in case of a conflict.

{{.}}
{{- end}}
