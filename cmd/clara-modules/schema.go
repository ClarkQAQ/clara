package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strings"
)

type schemaPart struct{ alias, path, fn string }

func (s *selection) schema(client string) error {
	body, err := s.schemaSource(client)
	if err != nil {
		return err
	}
	return writeGo("ent/"+client+"/schema/zz_modules.gen.go", body)
}

// Keep schema loading independent of the generated Ent clients.
func (s *selection) schemaSource(client string) (string, error) {
	types := map[string]string{}
	owners := map[string]*module{}
	parts := map[string]map[string][]schemaPart{}
	imports := map[string]string{}
	for _, id := range keys(s.Active) {
		dir := filepath.Join(s.Active[id].Dir, "schema", client)
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			return "", err
		}
		if len(files) == 0 {
			continue
		}
		alias := fmt.Sprintf("schema%d", len(imports))
		pkg := "clara/" + filepath.ToSlash(dir)
		for _, path := range files {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
			if err != nil {
				return "", err
			}
			for _, d := range f.Decls {
				switch d := d.(type) {
				case *ast.GenDecl:
					for _, sp := range d.Specs {
						decl, ok := sp.(*ast.TypeSpec)
						if !ok {
							continue
						}
						st, ok := decl.Type.(*ast.StructType)
						if !ok {
							continue
						}
						for _, field := range st.Fields.List {
							sel, ok := field.Type.(*ast.SelectorExpr)
							if !ok || len(field.Names) != 0 || sel.Sel.Name != "Schema" {
								continue
							}
							name := decl.Name.Name
							if old := types[name]; old != "" {
								return "", conflict(client+"."+name, imports[old], path)
							}
							imports[alias] = pkg
							types[name] = alias
							owners[name] = s.Active[id]
						}
					}
				case *ast.FuncDecl:
					if entity, ok := strings.CutPrefix(d.Name.Name, "Extend"); ok && d.Recv == nil {
						imports[alias] = pkg
						kind := "Edges"
						if d.Type.Results != nil && d.Type.Results.NumFields() == 1 {
							if result, ok := d.Type.Results.List[0].Type.(*ast.ArrayType); ok {
								if sel, ok := result.Elt.(*ast.SelectorExpr); ok {
									switch sel.Sel.Name {
									case "Field", "Index":
										if sel.Sel.Name == "Field" {
											kind = "Fields"
										} else {
											kind = "Indexes"
										}
										var matches bool
										entity, matches = strings.CutSuffix(entity, kind)
										if !matches {
											return "", fmt.Errorf("%s: expected Extend<Entity>%s", path, kind)
										}
									}
								}
							}
						}
						if parts[entity] == nil {
							parts[entity] = map[string][]schemaPart{}
						}
						parts[entity][kind] = append(parts[entity][kind], schemaPart{alias, path, d.Name.Name})
					}
				}
			}
		}
	}
	var b strings.Builder
	b.WriteString("package schema\nimport (\n")
	if len(parts) > 0 {
		b.WriteString("\"clara/internal/store/schemaext\"\n")
		b.WriteString("\"entgo.io/ent\"\n")
	}
	for _, alias := range keys(imports) {
		fmt.Fprintf(&b, "%s %q\n", alias, imports[alias])
	}
	b.WriteString(")\n")
	for _, t := range keys(types) {
		fmt.Fprintf(&b, "type %s struct{ %s.%s }\n", t, types[t], t)
	}
	for _, t := range keys(parts) {
		for _, kind := range keys(parts[t]) {
			entries := parts[t][kind]
			name := client + "." + t
			owner := owners[t]
			if owner == nil {
				return "", fmt.Errorf("%s: missing schema %s", entries[0].path, name)
			}
			if !slices.Contains(owner.SchemaExtensions[name], strings.ToLower(kind)) {
				return "", fmt.Errorf("%s: %s does not open %s.%s", entries[0].path, owner.Dir, name, kind)
			}
			typ := map[string]string{"Fields": "Field", "Edges": "Edge", "Indexes": "Index"}[kind]
			fmt.Fprintf(&b, "func (v %s) %s() []ent.%s {\nreturn schemaext.%s(%q, %q,v.%s.%s(),\n", t, kind, typ, kind, name, owner.Dir, t, kind)
			for _, part := range entries {
				fmt.Fprintf(&b, "schemaext.Part[ent.%s]{Source:%q, Values:%s.%s()},\n", typ, part.path, part.alias, part.fn)
			}
			b.WriteString(")\n}\n")
		}
	}
	return b.String(), nil
}
