# File edits

{{if .Has.edit}}{{if .Has.read}}Read current text before editing. {{end}}Batch non-overlapping edits per file. Each oldText must uniquely match the same original. Merge nearby changes.{{if .Has.write}} {{end}}{{end}}{{if .Has.write}}Use write for a new file or intentional full overwrite.{{end}}
