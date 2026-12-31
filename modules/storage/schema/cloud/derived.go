package schema

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"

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
				if err := mutation.SetField("search_path", strings.ToLower(strings.ToValidUTF8(string(path), "�"))); err != nil {
					return nil, err
				}
			}
			return next.Mutate(ctx, mutation)
		})
	}
}
