package coding

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"clara/internal/filelock"
	"clara/pkg/appwire"
	"clara/pkg/util/id"
	"go.yaml.in/yaml/v3"
)

func (c *Conversation) DraftSkill(ctx context.Context, turns []string) (appwire.SkillDraft, error) {
	var draft appwire.SkillDraft
	messages, err := c.Store.WorkflowMessages(ctx, turns)
	if err != nil {
		return draft, err
	}
	draft.SessionID = messages[0].Position.SessionID
	draft.RequestID = id.New("skill")
	draft.Name = "workflow-" + draft.RequestID[len(draft.RequestID)-8:]
	draft.Scope = "project"
	var body strings.Builder
	for _, m := range messages {
		if len(draft.TurnIDs) == 0 || draft.TurnIDs[len(draft.TurnIDs)-1] != m.Position.TurnID {
			draft.TurnIDs = append(draft.TurnIDs, m.Position.TurnID)
		}
		header := "Procedure"
		if m.Role == "user" {
			header = "Requirements"
			if draft.Description == "" {
				draft.Description = strings.Join(strings.Fields(m.Text), " ")
				if draft.Description == "" || len(draft.Description) > maxSkillDescriptionBytes {
					draft.Description = "Repeat the workflow described in the requirements."
				}
			}
		} else if m.Kind == "question" {
			header = "Clarify before proceeding"
		}
		fmt.Fprintf(&body, "## %s\n\n%s\n\n", header, m.Text)
		for _, attachment := range m.Attachments {
			fmt.Fprintf(&body, "Input file: %s\n\n", attachment.Filename)
		}
	}
	draft.Instructions = strings.TrimSpace(body.String())
	return draft, nil
}

func (c *Conversation) skillDestination(draft appwire.SkillDraft) (string, error) {
	var root string
	switch draft.Scope {
	case "project":
		root = filepath.Join(c.Workspace.Root, ".agents", "skills")
	case "personal":
		root = filepath.Join(c.Host.Config.Home, "skills")
	default:
		return "", errors.New("choose project or personal scope")
	}
	name := draft.Name
	if !filepath.IsLocal(name) || filepath.Base(name) != name || strings.HasPrefix(name, ".") || strings.TrimSpace(name) != name || len(name) > maxSkillNameBytes {
		return "", errors.New("use a skill directory name of 1–80 bytes")
	}
	if description := strings.TrimSpace(draft.Description); description == "" || len(description) > maxSkillDescriptionBytes {
		return "", errors.New("use a description of 1–1024 bytes")
	}
	if strings.TrimSpace(draft.Instructions) == "" {
		return "", errors.New("skill instructions are required")
	}
	return filepath.Join(root, name), nil
}

// A successful rename publishes the entire definition, including its request ID.
// A retry after a lost response discovers the original save and activation state.
func (c *Conversation) SaveSkillDraft(ctx context.Context, draft appwire.SkillDraft) (appwire.SavedSkill, error) {
	var result appwire.SavedSkill
	if draft.SessionID != c.Store.Meta().ID || draft.RequestID == "" {
		return result, errors.New("invalid skill draft or session")
	}
	lock, err := filelock.Acquire(ctx, filepath.Join(c.Host.Config.Home, "skills-state.lock"))
	if err != nil {
		return result, err
	}
	defer lock.Close()
	skills, _, err := c.Workspace.skillCatalog(ctx, c.Host.Config.Home, allSkillDefinitions)
	if err != nil {
		return result, err
	}
	for _, skill := range skills {
		if skill.requestID == draft.RequestID {
			return appwire.SavedSkill{RequestID: draft.RequestID, Source: skill.Source, Enabled: skill.Enabled}, nil
		}
	}
	destination, err := c.skillDestination(draft)
	if err != nil {
		return result, err
	}
	for _, skill := range skills {
		if skill.Name == draft.Name {
			return result, errors.New("skill name already in use")
		}
	}
	if _, err := c.Store.WorkflowMessages(ctx, draft.TurnIDs); err != nil {
		return result, err
	}
	if _, err := os.Lstat(destination); err == nil {
		return result, errors.New("skill directory already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return result, err
	}
	header, err := yaml.Marshal(skillHeader{RequestID: draft.RequestID, Name: draft.Name, Description: strings.TrimSpace(draft.Description)})
	if err != nil {
		return result, err
	}
	document := "---\n" + string(header) + "---\n\n" + strings.TrimSpace(draft.Instructions) + "\n"
	root := filepath.Dir(destination)
	if err := os.MkdirAll(root, 0700); err != nil {
		return result, err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return result, err
	}
	destination = filepath.Join(root, draft.Name)
	temp, err := os.MkdirTemp(root, ".draft-*")
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(temp)
	if err := os.WriteFile(filepath.Join(temp, "SKILL.md"), []byte(document), 0600); err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if err := os.Rename(temp, destination); err != nil {
		return result, err
	}
	return appwire.SavedSkill{RequestID: draft.RequestID, Source: destination}, nil
}
