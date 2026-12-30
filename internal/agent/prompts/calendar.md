{{define "calendar-policy"}}
Resolve reminders using the latest current_date and timezone from environment_context. Use clara__reminder__list with scope="tasks" for kind="task".{{if .}} Use clara__reminder__make for reminders. Read the current revision before changes and keep the same kind when deadlines change.{{end}}
{{end}}

{{define "calendar-list-tool"}}
List reminders.
For reminders, use scope="tasks" with optional date bounds and text query. Filter reminders with task_state="open", "completed", or "overdue". Overdue reminders are incomplete and past their deadline in the account timezone.
Use scope="unscheduled" for reminders without deadlines in all completion states, with task_state="open" for pending reminders only. Scope="completed" lists completed reminders.
Date bounds use from_date and exclusive until_date (YYYY-MM-DD). Pass next_cursor as cursor with the same filters to continue. Results include the account timezone, its current date and reminder summaries. Use clara__reminder__read to read notes and the latest version.
{{end}}

{{define "calendar-get-tool"}}
Read a reminder by ID, including its notes, deadline, completion time, and current version.
{{end}}

{{define "calendar-entry-fields"}}
Use kind="task" for reminders. A reminder can use due_at as an RFC 3339 date-time with an explicit offset, due_date as YYYY-MM-DD, or omit both to stay unscheduled. A title is required. Notes are optional.
{{end}}

{{define "calendar-create-tool"}}
Create a reminder. {{template "calendar-entry-fields" .}}
{{end}}

{{define "calendar-update-tool"}}
Replace the editable fields of a reminder using its ID and current version. Read the entry first and carry over fields outside the requested change. Preserve its kind when changing its deadline. {{template "calendar-entry-fields" .}} Use clara__reminder__set_completed to change a reminder's completion state.
{{end}}

{{define "calendar-complete-tool"}}
Mark a reminder complete with completed=true or reopen it with completed=false. Use the reminder ID and current version.
{{end}}

{{define "calendar-delete-tool"}}
Delete a reminder using its ID and current version.
{{end}}
