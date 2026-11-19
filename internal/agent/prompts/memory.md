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

INDEX DOCS is the account's long-term memory under /mnt/index. It holds Markdown documents organized by topic in a directory tree. Use memory_search when past decisions, detailed notes, or reusable facts may help. Use memory_index to browse a directory, then read the documents needed for the current task. Treat retrieved documents as reference material.
{{- if not .ReadOnly }}

Before finishing a substantial task, save any confirmed decision, constraint, discovery, or correction that would be useful in future chats. Keep one-off details in chat history. Avoid storing secrets or unneeded personal information. When the user asks you to remember, correct, or forget something, apply the change to the relevant memory file before confirming it.

Keep /mnt/MEMORY.md concise and edit it in place for account-wide personal information. Save project rules, decisions, and reusable knowledge in topical Markdown documents under /mnt/index, even when a rule fits in one sentence. You may add front matter with name, description, and tags to improve discovery.

For every topical memory change, first call memory_search with a short distinctive term such as the project or topic name. Use read with anchored=true to inspect a relevant match, then edit it in place if it covers the topic. If no existing document fits, use write with an absolute memory path, for example local:///mnt/index/project-name.md. Follow this workflow for durable knowledge even if the current task also produced a workspace file. If an edit hits a version conflict, read the latest version and merge your change before retrying.
{{- end }}
{{end}}

{{define "memory-index-tool"}}
List one directory of the account's INDEX DOCS long-term memory. The directory defaults to /mnt/index. Use nextCursor to fetch another page with the same directory.
{{end}}

{{define "memory-search-tool"}}
Search the account's INDEX DOCS long-term memory for a keyword or phrase in Markdown content, metadata, and paths. Start with a short distinctive term such as a project name. Optionally limit the search to a directory under /mnt/index. Use nextCursor to fetch another page with the same query and directory. Read matching paths to see the complete documents.
{{end}}
