// Package jsonmerge combines objects decoded into map[string]any.
package jsonmerge

import (
	"maps"
	"reflect"
	"slices"
)

// Overlay merges src into dst in place, retaining explicit null values.
func Overlay(dst, src map[string]any) {
	for k, v := range src {
		if child, ok := v.(map[string]any); ok {
			old, ok := dst[k].(map[string]any)
			if !ok {
				old = map[string]any{}
				dst[k] = old
			}
			Overlay(old, child)
		} else {
			dst[k] = v
		}
	}
}

// Patch returns a merged object with null-valued keys removed.
// Unchanged subtrees are shared with current.
func Patch(current, patch map[string]any) map[string]any {
	updated := make(map[string]any, len(current)+len(patch))
	maps.Copy(updated, current)
	for key, value := range patch {
		switch value := value.(type) {
		case nil:
			delete(updated, key)
		case map[string]any:
			previous, _ := updated[key].(map[string]any)
			updated[key] = Patch(previous, value)
		default:
			updated[key] = value
		}
	}
	return updated
}

// Apply writes edits into current, preserving changes made since base.
// It returns whether current changed and the sorted dotted paths of conflicts.
func Apply(base, current, edits map[string]any) (changed bool, conflicts []string) {
	changed = mergeEdits(base, current, edits, "", &conflicts)
	slices.Sort(conflicts)
	return changed, conflicts
}

func mergeEdits(base, current, edits map[string]any, prefix string, conflicts *[]string) bool {
	changed := false
	for key, edit := range edits {
		before, had := base[key]
		now, has := current[key]
		if has && reflect.DeepEqual(now, edit) || had && reflect.DeepEqual(before, edit) {
			continue
		}
		if nested, ok := edit.(map[string]any); ok {
			was, oldObject := before.(map[string]any)
			next, newObject := now.(map[string]any)
			if (!had || oldObject) && (!has && !had || newObject) {
				if next == nil {
					next = make(map[string]any)
				}
				if (!has && len(nested) == 0) || mergeEdits(was, next, nested, prefix+key+".", conflicts) {
					current[key] = next
					changed = true
				}
				continue
			}
		}
		if had != has || !reflect.DeepEqual(before, now) {
			*conflicts = append(*conflicts, prefix+key)
			continue
		}
		current[key] = edit
		changed = true
	}
	return changed
}
