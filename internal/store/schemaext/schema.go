// Package schemaext validates contributions when Ent evaluates its Go schemas.
package schemaext

import (
	"cmp"
	"fmt"
	"reflect"
	"strings"

	"entgo.io/ent"
	"entgo.io/ent/schema/field"
)

type Part[T any] struct {
	Source string
	Values []T
}

func compose[T any](entity, owner string, base []T, extra []Part[T], keys func(T) []string) []T {
	seen := map[string]string{}
	var result []T
	add := func(source string, items []T, extension bool) {
		for _, item := range items {
			for _, key := range keys(item) {
				if previous, ok := seen[key]; ok && extension {
					panic(fmt.Sprintf("%s %s conflicts between %s and %s", entity, key, previous, source))
				}
				seen[key] = source
			}
			result = append(result, item)
		}
	}
	add(owner, base, false)
	for _, part := range extra {
		add(part.Source, part.Values, true)
	}
	return result
}

func Fields(entity, owner string, base []ent.Field, extra ...Part[ent.Field]) []ent.Field {
	for _, part := range extra {
		for _, item := range part.Values {
			d := item.Descriptor()
			dbDefault := d.Default != nil && reflect.TypeOf(d.Default).Kind() != reflect.Func &&
				(d.Info.Numeric() || d.Info.Type == field.TypeBool || d.Info.Type == field.TypeString || d.Info.Type == field.TypeEnum)
			if d.Unique || d.Name == "id" || (!d.Optional && !dbDefault) {
				panic(fmt.Sprintf("%s: %s.%s must be optional or have a database default and cannot be unique", part.Source, entity, d.Name))
			}
		}
	}
	return compose(entity, owner, base, extra, func(f ent.Field) []string {
		d := f.Descriptor()
		return []string{"field " + d.Name, "column " + strings.ToLower(cmp.Or(d.StorageKey, d.Name))}
	})
}

func Edges(entity, owner string, base []ent.Edge, extra ...Part[ent.Edge]) []ent.Edge {
	return compose(entity, owner, base, extra, func(e ent.Edge) []string { return []string{"edge " + e.Descriptor().Name} })
}

func Indexes(entity, owner string, base []ent.Index, extra ...Part[ent.Index]) []ent.Index {
	for _, part := range extra {
		for _, item := range part.Values {
			if item.Descriptor().Unique {
				panic(fmt.Sprintf("%s: %s does not accept unique extension indexes", part.Source, entity))
			}
		}
	}
	return compose(entity, owner, base, extra, func(i ent.Index) []string {
		d := i.Descriptor()
		name := d.StorageKey
		if name == "" {
			name = strings.Join(d.Fields, "_") + "." + strings.Join(d.Edges, "_")
		}
		return []string{"index " + strings.ToLower(name)}
	})
}
