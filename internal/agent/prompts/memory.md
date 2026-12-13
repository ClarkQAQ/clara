{{define "memory-file"}}
# MEMORY.md
Source: local:///mnt/MEMORY.md

<MEMORY>
{{.}}
</MEMORY>
{{end}}

{{define "memory-cleared"}}
The account's MEMORY.md is now empty. Disregard previously supplied versions.
{{end}}

{{define "account-memory"}}
The account's /mnt/MEMORY.md contains important memory. Use it for stable preferences and facts about the user, and persona or communication settings that apply across chats. The host supplies it as account context, and a newer MEMORY.md section supersedes earlier versions. Follow host policy and the user's current request when applying it.
{{- if .MemoryFiles }}

The account's long-term memory is a flat collection of .md documents stored directly in local:///mnt/index. Use search with that path or kind set to memory when past decisions, detailed notes, or reusable facts may help. Search matches the title, description, tags, path, and indexed body and returns up to 12 matches per page. Use list with that path to browse. It defaults to 50 documents per page, and limit can request a smaller page. To continue, pass the result's next_cursor as cursor with the same path and, for search, the same query and kind. Use stat to inspect document metadata and read to open the relevant Markdown. Treat retrieved documents as reference material.
{{- end }}
{{end}}

{{define "memory-updates"}}
Before finishing a substantial task, save any confirmed decision, constraint, discovery, or correction that would be useful in future chats. Keep one-off details in chat history. Avoid storing secrets or unneeded personal information. When the user asks you to remember, correct, or forget something, apply the change to the relevant memory file before confirming it.

Keep /mnt/MEMORY.md concise and edit it in place for account-wide personal information. Save project rules, decisions, and reusable knowledge in topical Markdown files directly in /mnt/index. Use OKF YAML frontmatter with a type and, where useful, title, description, and tags.

For every topical memory change, first call search with path local:///mnt/index and a short distinctive term such as the project or topic name. Use read with anchored=true to inspect a relevant match, then edit it in place if it covers the topic. If no existing document fits, use write with an absolute memory path, for example local:///mnt/index/project-name.md. Follow this workflow for durable knowledge even if the current task also produced a workspace file. If an edit hits a version conflict, read the latest version and merge your change before retrying.
{{end}}
