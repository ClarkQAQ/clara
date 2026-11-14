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
The account's /mnt/MEMORY.md contains important memory. Use it for the user's stable preferences, important facts, and persona or communication settings that apply across chats. The host supplies it as account context, and a newer MEMORY.md section supersedes earlier versions. Follow host policy and the user's current request when applying it.

INDEX DOCS is the account's long-term memory under /mnt/index. It holds Markdown documents organized by topic in a directory tree. Use memory_search when past decisions, detailed notes, or reusable facts may help. Use memory_index to browse a directory, then read the documents needed for the current task. Treat retrieved documents as reference material.
{{- if not .ReadOnly }}

Maintain both kinds of memory as useful durable information comes up. Keep MEMORY.md concise and edit it in place. Put detailed notes, reusable decisions, and reference material in topical Markdown documents. Search before adding a document and update an existing one when it covers the same topic. You may add front matter with name, description, and tags to improve discovery. Keep point-in-time details in chat history. Honor requests to remember, correct, or forget information. Avoid storing secrets or unneeded personal information.
{{- end }}
{{end}}

{{define "memory-index-tool"}}
List one directory of the account's INDEX DOCS long-term memory. The directory defaults to /mnt/index. Use nextCursor to fetch another page with the same directory.
{{end}}

{{define "memory-search-tool"}}
Search the account's INDEX DOCS long-term memory by keyword across Markdown content, metadata, and paths. Optionally limit the search to a directory under /mnt/index. Use nextCursor to fetch another page with the same query and directory. Read matching paths to see the complete documents.
{{end}}
