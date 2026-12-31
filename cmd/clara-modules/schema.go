package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
)

// Embed the original schemas so fields, indexes, hooks and defaults stay in their
// owning packages. Only associations contributed by other modules are assembled.
func (s *selection) schema(client string) error {
	types := map[string]string{}
	edges := map[string][]string{}
	imports := map[string]string{}
	for _, id := range keys(s.Active) {
		dir := filepath.Join(s.Active[id].Dir, "schema", client)
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			return err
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
				return err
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
								return conflict(client+"."+name, imports[old], path)
							}
							imports[alias] = pkg
							types[name] = alias
						}
					}
				case *ast.FuncDecl:
					if entity, ok := strings.CutPrefix(d.Name.Name, "Extend"); ok && d.Recv == nil {
						imports[alias] = pkg
						edges[entity] = append(edges[entity], alias+"."+d.Name.Name+"()")
					}
				}
			}
		}
	}
	var b strings.Builder
	b.WriteString("package schema\nimport (\n")
	if len(edges) > 0 {
		b.WriteString("\"entgo.io/ent\"\n")
	}
	for _, alias := range keys(imports) {
		fmt.Fprintf(&b, "%s %q\n", alias, imports[alias])
	}
	b.WriteString(")\n")
	for _, t := range keys(types) {
		fmt.Fprintf(&b, "type %s struct{ %s.%s }\n", t, types[t], t)
	}
	for _, t := range keys(edges) {
		if types[t] == "" {
			return fmt.Errorf("%s: missing schema %s for %v", client, t, edges[t])
		}
		fmt.Fprintf(&b, "func (v %s) Edges() []ent.Edge {\ne := v.%s.Edges()\n", t, t)
		for _, fn := range edges[t] {
			fmt.Fprintf(&b, "e=append(e,%s...)\n", fn)
		}
		b.WriteString("return e\n}\n")
	}
	return writeGo("ent/"+client+"/schema/zz_modules.gen.go", b.String())
}
