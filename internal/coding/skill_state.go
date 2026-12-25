package coding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"clara/internal/filelock"
)

type skillPreferences struct {
	EnabledDrafts map[string]string `json:"enabled_drafts,omitempty"`
	Version       int               `json:"version"`
	Disabled      []string          `json:"disabled,omitempty"`
}

func readSkillPreferences(home string) (skillPreferences, error) {
	state := skillPreferences{Version: 1}
	body, err := readRegularFile(filepath.Join(home, "skills-state.json"), 0)
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	if err := json.Unmarshal(body, &state); err != nil || state.Version != 1 {
		return state, errors.New("invalid skills-state.json: expected version 1")
	}
	return state, nil
}

func skillFile(source string) (string, error) {
	return filepath.EvalSymlinks(filepath.Join(source, "SKILL.md"))
}

// ManageSkills includes disabled skills; Skills and model tools expose enabled ones.
func (c *Conversation) ManageSkills(ctx context.Context) ([]Skill, error) {
	skills, _, err := c.Workspace.skillCatalog(ctx, c.Host.Config.Home, managedSkills)
	return skills, err
}

func (c *Conversation) SetSkillEnabled(ctx context.Context, source string, enabled bool) error {
	return c.SetSavedSkillEnabled(ctx, source, "", enabled)
}

func (c *Conversation) SetSavedSkillEnabled(ctx context.Context, source, requestID string, enabled bool) error {
	home := c.Host.Config.Home
	if err := os.MkdirAll(home, 0700); err != nil {
		return err
	}
	lock, err := filelock.Acquire(ctx, filepath.Join(home, "skills-state.lock"))
	if err != nil {
		return err
	}
	defer lock.Close()
	skills, err := c.ManageSkills(ctx)
	if err != nil {
		return err
	}
	at := slices.IndexFunc(skills, func(skill Skill) bool { return skill.Source == source })
	if at == -1 || requestID != "" && skills[at].requestID != requestID {
		return errors.New("skill is no longer available; reopen the skills list")
	}
	path, err := skillFile(source)
	if err != nil {
		return err
	}
	state, err := readSkillPreferences(home)
	if err != nil {
		return err
	}
	state.Disabled = slices.DeleteFunc(state.Disabled, func(value string) bool { return value == path })
	delete(state.EnabledDrafts, path)
	if requestID := skills[at].requestID; requestID != "" {
		if enabled {
			if state.EnabledDrafts == nil {
				state.EnabledDrafts = make(map[string]string)
			}
			state.EnabledDrafts[path] = requestID
		}
	} else if !enabled {
		state.Disabled = append(state.Disabled, path)
	}
	slices.Sort(state.Disabled)
	body, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if len(body) > 1<<20 {
		return errors.New("skill preferences exceed 1 MiB")
	}
	file, err := os.CreateTemp(home, ".skills-state-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(body)
	err = errors.Join(writeErr, file.Sync(), file.Close())
	if err == nil {
		err = os.Rename(file.Name(), filepath.Join(home, "skills-state.json"))
	}
	if err != nil {
		return fmt.Errorf("save skill preferences: %w", err)
	}
	return nil
}
