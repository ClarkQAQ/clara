{{define "memory-file"}}
# MEMORY.md
Source: local:///MEMORY.md

<MEMORY>
{{.}}
</MEMORY>
{{end}}

{{define "memory-cleared"}}
The account's MEMORY.md is now empty. Disregard previously supplied versions.
{{end}}

{{define "account-memory"}}
Use the latest MEMORY.md for stable account preferences. Current instructions take priority.{{if and .MemoryFiles .Search}} Use clara__library__list with type="memory" for topical notes, omit query to browse and read relevant matches. Pass next_cursor as cursor with the same path, type and query.{{end}}
{{end}}

{{define "memory-updates"}}
Before finishing a substantial task, preserve reusable decisions and corrections. Leave one-off details in chat. Avoid saving secrets or unnecessary personal data. Apply requests to remember, correct or forget before confirming. Edit /MEMORY.md for account-wide facts. For topical notes, first clara__library__list with type="memory", read the closest match and edit it or write a new note. Reread and merge after conflicts.
{{end}}
