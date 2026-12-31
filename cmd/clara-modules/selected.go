package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

const selectedRoot = "internal/selected"
const selectedImport = "clara/" + selectedRoot + "/"

// Only generate bindings for packages imported through a logical module ID.
// Read source instead of loading the build graph, which can still contain
// imports of a previous selection or conflicts in generated clients.
func (s *selection) selectedPackages(bindings map[string]*source) (map[string]string, error) {
	out := map[string]string{}
	roots := []string{"cmd", "internal", "pkg", "examples"}
	for _, id := range keys(s.Active) {
		roots = append(roots, s.Active[id].Dir)
	}
	for _, dir := range roots {
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			continue
		}
		err := filepath.WalkDir(dir, func(file string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "node_modules" || d.Name() == "testdata" || filepath.ToSlash(file) == selectedRoot || filepath.ToSlash(file) == "internal/rpc" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(file, ".go") || d.Name() == "zz_modules.gen.go" && bindings[file] == nil {
				return nil
			}
			f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			for _, spec := range f.Imports {
				name, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					return err
				}
				tail, ok := strings.CutPrefix(name, selectedImport)
				if !ok {
					continue
				}
				id, sub, _ := strings.Cut(tail, "/")
				if owner := s.Active[id]; owner != nil {
					out[tail] = path.Join(owner.Dir, sub)
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Retain the source filename on constrained bindings so the Go compiler
// applies the same OS, architecture and build tags on every checkout.
func platformSuffixes() (map[string]bool, error) {
	b, err := exec.Command("go", "tool", "dist", "list").Output()
	if err != nil {
		return nil, err
	}
	suffixes := map[string]bool{}
	for _, platform := range strings.Fields(string(b)) {
		osName, arch, _ := strings.Cut(platform, "/")
		suffixes[osName], suffixes[arch] = true, true
	}
	return suffixes, nil
}

type bindingGroup struct {
	tags  string
	files []string
}

func bindingGroups(dir string, bindings map[string]*source, platforms map[string]bool) (map[string]*bindingGroup, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}
	groups := map[string]*bindingGroup{}
	for _, file := range files {
		name := filepath.Base(file)
		if strings.HasPrefix(name, "_") || strings.HasPrefix(name, ".") || strings.HasSuffix(name, "_test.go") || name == "zz_modules.gen.go" && bindings[file] == nil {
			continue
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		var tags string
		for line := range strings.Lines(string(data)) {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "package ") {
				break
			}
			if strings.HasPrefix(trimmed, "//go:build ") || strings.HasPrefix(trimmed, "// +build ") {
				tags += trimmed + "\n"
			}
		}
		key := "zz_modules.gen.go"
		if i := strings.LastIndexByte(name, '_'); tags != "" || i >= 0 && platforms[strings.TrimSuffix(name[i+1:], ".go")] {
			key = "zz_modules_gen_" + name
		}
		if groups[key] == nil {
			groups[key] = &bindingGroup{tags: tags}
		}
		groups[key].files = append(groups[key].files, file)
	}
	if len(groups) == 0 {
		return nil, fmt.Errorf("no Go package in %s", dir)
	}
	return groups, nil
}

// Go has no package aliases. Type aliases retain exact type identity for Ent,
// service injection and method sets, including across different consumers.
func packageBinding(dir string, g *bindingGroup, skipEmpty bool) (string, error) {
	name := ""
	declarations := map[string]string{}
	imports := map[string]string{"impl": "clara/" + dir}
	for _, file := range g.files {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, file, nil, parser.SkipObjectResolution)
		if err != nil {
			return "", err
		}
		name = f.Name.Name
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch v := spec.(type) {
					case *ast.TypeSpec:
						n := v.Name.Name
						if !v.Name.IsExported() {
							continue
						}
						params, args, err := typeParameters(fset, f, v.TypeParams, imports)
						if err != nil {
							return "", err
						}
						declarations[n] = fmt.Sprintf("type %s%s = impl.%s%s", n, params, n, args)
					case *ast.ValueSpec:
						for _, ident := range v.Names {
							if ident.IsExported() {
								declarations[ident.Name] = fmt.Sprintf("%s %s = impl.%s", d.Tok, ident.Name, ident.Name)
							}
						}
					}
				}
			case *ast.FuncDecl:
				if d.Recv != nil || !d.Name.IsExported() {
					continue
				}
				n := d.Name.Name
				if d.Type.TypeParams == nil {
					declarations[n] = fmt.Sprintf("var %s = impl.%s", n, n)
					continue
				}
				wrapper, err := genericFunction(fset, f, d, imports)
				if err != nil {
					return "", err
				}
				declarations[n] = wrapper
			}
		}
	}
	var b strings.Builder
	if g.tags != "" {
		b.WriteString(g.tags + "\n")
	}
	fmt.Fprintf(&b, "package %s\n", name)
	if len(declarations) == 0 {
		if skipEmpty {
			return "", nil
		}
		return b.String() + "import _ " + strconv.Quote("clara/"+dir) + "\n", nil
	}
	for _, alias := range keys(imports) {
		fmt.Fprintf(&b, "import %s %q\n", alias, imports[alias])
	}
	for _, n := range keys(declarations) {
		fmt.Fprintln(&b, declarations[n])
	}
	return b.String(), nil
}

func signatureImports(f *ast.File, node ast.Node, imports map[string]string) {
	ast.Inspect(node, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}
		for _, spec := range f.Imports {
			src, _ := strconv.Unquote(spec.Path.Value)
			alias := path.Base(src)
			if spec.Name != nil {
				alias = spec.Name.Name
			}
			if alias == id.Name {
				imports[alias] = src
				break
			}
		}
		return false
	})
}

func typeParameters(fset *token.FileSet, f *ast.File, list *ast.FieldList, imports map[string]string) (string, string, error) {
	if list == nil {
		return "", "", nil
	}
	var names, params []string
	for _, field := range list.List {
		var constraint bytes.Buffer
		if err := format.Node(&constraint, fset, field.Type); err != nil {
			return "", "", err
		}
		signatureImports(f, field.Type, imports)
		for _, id := range field.Names {
			names = append(names, id.Name)
			params = append(params, id.Name+" "+constraint.String())
		}
	}
	return "[" + strings.Join(params, ",") + "]", "[" + strings.Join(names, ",") + "]", nil
}

// Generic functions cannot be assigned to a variable before instantiation.
func genericFunction(fset *token.FileSet, f *ast.File, d *ast.FuncDecl, imports map[string]string) (string, error) {
	_, types, err := typeParameters(fset, f, d.Type.TypeParams, imports)
	if err != nil {
		return "", err
	}
	var args []string
	for _, p := range d.Type.Params.List {
		if len(p.Names) == 0 {
			p.Names = []*ast.Ident{ast.NewIdent("_")}
		}
		for _, id := range p.Names {
			if id.Name == "_" {
				id.Name = fmt.Sprintf("arg%d", len(args))
			}
			arg := id.Name
			if _, ok := p.Type.(*ast.Ellipsis); ok {
				arg += "..."
			}
			args = append(args, arg)
		}
	}
	signatureImports(f, d.Type, imports)
	d.Body = nil
	var b bytes.Buffer
	if err := format.Node(&b, fset, d); err != nil {
		return "", err
	}
	b.WriteString(" {")
	if d.Type.Results != nil {
		b.WriteString(" return ")
	}
	fmt.Fprintf(&b, "impl.%s%s(%s) }", d.Name.Name, types, strings.Join(args, ","))
	return b.String(), nil
}

func (s *selection) bindPackages(files map[string]*source) error {
	packages, err := s.selectedPackages(files)
	if err != nil {
		return err
	}
	if len(packages) == 0 {
		return nil
	}
	platforms, err := platformSuffixes()
	if err != nil {
		return err
	}
	for _, logical := range keys(packages) {
		dir := packages[logical]
		groups, err := bindingGroups(dir, files, platforms)
		if err != nil {
			return fmt.Errorf("%s%s: %w", selectedImport, logical, err)
		}
		for _, name := range keys(groups) {
			skipEmpty := name != "zz_modules.gen.go" && groups["zz_modules.gen.go"] != nil
			body, err := packageBinding(dir, groups[name], skipEmpty)
			if err != nil {
				return fmt.Errorf("%s%s: %w", selectedImport, logical, err)
			}
			if body == "" {
				continue
			}
			file := filepath.Join(selectedRoot, logical, name)
			files[file] = nil
			if err := writeGo(file, body); err != nil {
				return err
			}
		}
	}
	return nil
}
