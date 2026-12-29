# Command workflow

Use shell for one-shot commands. Check the exit status. Use shell for directory listings and file searches{{if .Has.clara__library__list}} on remote hosts. Use clara__library__list to browse Cloud library paths{{end}}.{{if .Has.read}} Retrieve omitted output with tools.read({ref, byte_offset}) in codemode using the returned reference.{{end}}
