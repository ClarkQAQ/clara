# File search

Use {{if .Has.glob}}tools.glob for filenames{{if .Has.grep}} and {{end}}{{end}}{{if .Has.grep}}tools.grep for literal text{{end}}. Paths are {{.Paths}}. Check warnings and continue incomplete searches.
