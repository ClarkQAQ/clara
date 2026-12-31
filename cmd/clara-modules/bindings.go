package main

import (
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

type source struct {
	imports      map[string]string
	declarations strings.Builder
}

func packageAt(dir string) (string, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return "", err
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") || strings.HasSuffix(file, "zz_modules.gen.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.PackageClauseOnly)
		if err != nil {
			return "", err
		}
		return f.Name.Name, nil
	}
	return "", fmt.Errorf("no host Go package in %s", dir)
}

func relative(dir, src string) string {
	r, err := filepath.Rel(dir, src)
	if err != nil {
		panic(err)
	}
	if !strings.HasPrefix(r, ".") {
		r = "./" + r
	}
	return filepath.ToSlash(r)
}

func (s *selection) bindings() error {
	var catalog strings.Builder
	catalog.WriteString("package catalog\nvar scripts=map[string]struct{}{\n")

	if s.Active["agent"] != nil {
		for _, id := range keys(s.Active) {
			m := s.Active[id]
			for _, name := range m.Tools {
				fmt.Fprintf(&catalog, "%q:{},\n", name)
			}
		}
	}
	if err := writeGo("pkg/tool/catalog/zz_modules.gen.go", catalog.String()+"}\n"); err != nil {
		return err
	}
	files := map[string]*source{}
	for _, id := range keys(s.Active) {
		m := s.Active[id]
		for _, k := range keys(m.Points) {
			p := m.Points[k]
			dir := filepath.Join(m.Dir, p.Go)
			file := filepath.Join(dir, "zz_modules.gen.go")
			if p.Web != "" {
				dir = filepath.Join(m.Dir, p.Web)
				file = filepath.Join(dir, "modules.gen.ts")
			}
			if files[file] == nil {
				files[file] = &source{imports: map[string]string{}}
			}
			f := files[file]
			var values, fields, states []string
			for _, v := range s.Values[k] {
				src := filepath.Join(v.Dir, v.From)
				expr := v.Symbol
				if p.Web != "" {
					path := relative(dir, src)
					// The Web bootstrap also runs while Vite loads its config,
					// before its module aliases are available.
					if v.Dir != m.Dir && !strings.HasPrefix(filepath.ToSlash(dir), "web/") {
						path = "@clara/" + v.ID + "/" + v.From
					}
					if p.Lazy {
						expr = fmt.Sprintf("() => import(%q).then(m => ({default: m.%s}))", path, v.Symbol)
					} else {
						expr = fmt.Sprintf("item%d", len(f.imports))
						f.imports[expr] = fmt.Sprintf("import { %s as %s } from %q", v.Symbol, expr, path)
					}
				} else if src != dir {
					if v.Dir != m.Dir && filepath.IsLocal(p.Go) {
						src = filepath.Join(selectedRoot, v.ID, v.From)
					}
					alias, ok := f.imports[src]
					if !ok {
						alias = fmt.Sprintf("item%d", len(f.imports))
						f.imports[src] = alias
					}
					expr = alias + "." + v.Symbol
				}
				if p.Embed {
					fields = append(fields, expr)
					prefix := strings.TrimSuffix(expr, v.Symbol)
					state := ""
					if v.State != "" {
						states = append(states, v.Symbol+" "+prefix+v.State)
						state = "&s." + v.Symbol
					}
					if v.Factory != "" {
						if state != "" {
							state = ", " + state
						}
						expr = fmt.Sprintf("%s: %s%s(ctx%s)", v.Symbol, prefix, v.Factory, state)
					} else {
						if state != "" {
							state = ", State: " + state
						}
						expr = fmt.Sprintf("%s: %s{Context: ctx%s}", v.Symbol, expr, state)
					}
				} else if p.Many {
					expr = fmt.Sprintf("%q: %s", v.Key, expr)
				}
				values = append(values, expr)
			}
			if p.Web != "" {
				value := strings.Join(values, ", ")
				if p.Many {
					value = "{" + value + "}"
				} else if value == "" {
					value = "undefined"
				}
				fmt.Fprintf(&f.declarations, "export const %s = %s\n", p.Name, value)
			} else if p.Embed {
				fmt.Fprintf(&f.declarations, "type %s struct {\n%s\n}\n", p.Name, strings.Join(fields, "\n"))
				fmt.Fprintf(&f.declarations, "type %sState struct {\n%s\n}\n", p.Name, strings.Join(states, "\n"))
				fmt.Fprintf(&f.declarations, "func (s *%sState) bind(ctx *%s) %s {\nreturn %s{\n", p.Name, p.Type, p.Name, p.Name)
				for _, value := range values {
					fmt.Fprintf(&f.declarations, "%s,\n", value)
				}
				f.declarations.WriteString("}\n}\n")
			} else {
				if p.Many {
					fmt.Fprintf(&f.declarations, "var %s = map[string]%s{%s}\n", p.Name, p.Type, strings.Join(values, ","))
				} else {
					fmt.Fprintf(&f.declarations, "var %s %s", p.Name, p.Type)
					if len(values) > 0 {
						fmt.Fprintf(&f.declarations, " = %s", values[0])
					}
					f.declarations.WriteString("\n")
				}
			}
		}
	}
	for _, path := range keys(files) {
		f := files[path]
		var b strings.Builder
		if strings.HasSuffix(path, ".ts") {
			b.WriteString(header)
			for _, key := range keys(f.imports) {
				fmt.Fprintln(&b, f.imports[key])
			}
			if err := write(path, []byte(b.String()+"\n"+f.declarations.String())); err != nil {
				return err
			}
		} else {
			name, err := packageAt(filepath.Dir(path))
			if err != nil {
				return err
			}
			fmt.Fprintf(&b, "package %s\n", name)
			for _, src := range keys(f.imports) {
				fmt.Fprintf(&b, "import %s %q\n", f.imports[src], "clara/"+filepath.ToSlash(src))
			}
			if err := writeGo(path, b.String()+f.declarations.String()); err != nil {
				return err
			}
		}
	}
	if err := s.bindPackages(files); err != nil {
		return err
	}
	return s.cleanBindings(files)
}

// A module can move or remove the last point hosted in a package.
// Keep a replaced upstream implementation intact for future merges.
func (s *selection) cleanBindings(files map[string]*source) error {
	roots := []string{"cmd", "internal", "web/src"}
	for _, id := range keys(s.Active) {
		roots = append(roots, s.Active[id].Dir)
	}
	for _, root := range roots {
		if _, err := os.Stat(root); os.IsNotExist(err) {
			continue
		}
		if err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			generated := d.Name() == "zz_modules.gen.go" || d.Name() == "modules.gen.ts" || strings.HasPrefix(d.Name(), "zz_modules_gen_")
			if _, keep := files[path]; d.IsDir() || keep || !generated {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if generatedBy(data, header) {
				return os.Remove(path)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *selection) web() error {
	paths := map[string][]string{}
	for id, m := range s.Active {
		paths["@clara/"+id+"/*"] = []string{relative("web", m.Dir) + "/*"}
	}
	config, err := json.MarshalIndent(map[string]any{"compilerOptions": map[string]any{"paths": paths}}, "", "  ")
	if err != nil {
		return err
	}
	if err := write("web/tsconfig.modules.json", append(config, '\n')); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s.Routes, "", "  ")
	if err != nil {
		return err
	}
	if err = write("web/app-routes.json", append(data, '\n')); err != nil {
		return err
	}
	const dir = "web/src/shared/i18n"
	messages, err := filepath.Glob(dir + "/messages/*.ts")
	if err != nil {
		return err
	}
	for _, id := range keys(s.Active) {
		path := s.Active[id].Dir + "/web/messages.ts"
		if _, err := os.Stat(path); err == nil {
			messages = append(messages, "@clara/"+id+"/web/messages")
		}
	}
	var b strings.Builder
	b.WriteString(header)
	var catalogs, spreads []string
	for i, path := range messages {
		name := fmt.Sprintf("messages%d", i)
		if !strings.HasPrefix(path, "@clara/") {
			path = relative(dir, strings.TrimSuffix(path, ".ts"))
		}
		fmt.Fprintf(&b, "import %s from %q\n", name, path)
		catalogs = append(catalogs, name)
		spreads = append(spreads, "..."+name)
	}
	fmt.Fprintf(&b, "\nexport const catalogs = { %s }\nexport const messages = {\n  %s,\n}\n", strings.Join(catalogs, ", "), strings.Join(spreads, ",\n  "))
	return write(dir+"/catalog.ts", []byte(b.String()))
}
