package blob

import (
	"context"
	_ "embed"
	"errors"
	"io/fs"
	"slices"
	"strings"

	ent "clara/ent/cloud"
)

const HomeGreetingsPath = "/GREETINGS.txt"

//go:embed defaults/greetings.txt
var builtinHomeGreetings []byte

var defaultHomeGreetings = accountDefault(HomeGreetings, builtinHomeGreetings)

func UsesDefaultHomeGreetings(greetings []string) bool {
	return slices.Equal(greetings, greetingLines(defaultHomeGreetings))
}

// ReadHomeGreetings restores the defaults when the account has no greetings.
func (s *Store) ReadHomeGreetings(ctx context.Context, account string) ([]string, error) {
	store := s.Scope(HomeGreetings)
	body, err := store.Read(ctx, account, HomeGreetingsPath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	greetings := greetingLines(body)
	if len(greetings) != 0 {
		return greetings, nil
	}

	err = store.writeUploads(ctx, account, func(tx *ent.Tx, uploads *[]string) error {
		// Recheck under the same account lock used by Agent writes and deletes.
		entry, err := store.findFile(ctx, tx.Client(), account, HomeGreetingsPath)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if entry.digest != nil && entry.Size != 0 {
			current, err := store.readFileBlob(ctx, HomeGreetingsPath, *entry.digest, entry.Size, entry.checksum)
			if err != nil {
				return err
			}
			greetings = greetingLines(current)
			if len(greetings) != 0 {
				return nil
			}
		}
		return store.writeDefaultFile(ctx, tx, account, HomeGreetingsPath, defaultHomeGreetings, entry, uploads)
	})
	if err != nil {
		return nil, err
	}
	if len(greetings) == 0 {
		greetings = greetingLines(defaultHomeGreetings)
	}
	return greetings, nil
}

func greetingLines(body []byte) []string {
	var greetings []string
	for line := range strings.SplitSeq(string(body), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			greetings = append(greetings, line)
		}
	}
	return greetings
}
