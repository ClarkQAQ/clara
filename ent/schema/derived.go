package schema

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"unicode/utf8"

	"entgo.io/ent"
)

func filePathHook(searchable bool) ent.Hook {
	return func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, mutation ent.Mutation) (ent.Value, error) {
			value, changed := mutation.Field("path")
			if !changed {
				if _, changed := mutation.Field("path_hash"); changed {
					return nil, errors.New("path hash can only change with its path")
				}
				if _, changed := mutation.Field("search_path"); changed {
					return nil, errors.New("search path can only change with its path")
				}
				return next.Mutate(ctx, mutation)
			}
			path := value.([]byte)
			digest := sha256.Sum256(path)
			if err := mutation.SetField("path_hash", digest[:]); err != nil {
				return nil, err
			}
			if searchable {
				if !utf8.Valid(path) {
					return nil, errors.New("special file path must be valid UTF-8")
				}
				if err := mutation.SetField("search_path", strings.ToLower(string(path))); err != nil {
					return nil, err
				}
			}
			return next.Mutate(ctx, mutation)
		})
	}
}

func searchTextHook(next ent.Mutator) ent.Mutator {
	return ent.MutateFunc(func(ctx context.Context, mutation ent.Mutation) (ent.Value, error) {
		for _, name := range []string{"name", "description", "tags", "body"} {
			value, changed := mutation.Field(name)
			if !changed {
				if _, changed := mutation.Field("search_" + name); changed {
					return nil, errors.New("search text can only change with its source")
				}
				continue
			}
			if err := mutation.SetField("search_"+name, strings.ToLower(value.(string))); err != nil {
				return nil, err
			}
		}
		return next.Mutate(ctx, mutation)
	})
}
