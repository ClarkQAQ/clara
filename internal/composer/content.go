// Package composer describes the ordered text and references saved with a web message.
package composer

import "strings"

type ModelSelection struct {
	Alias, Effort string
	RuntimeMode   string `json:",omitempty"`
}

type Content struct {
	Parts []Part `json:"parts"`
}

type Part struct {
	Text   string  `json:"text,omitempty"`
	Skill  *Skill  `json:"skill,omitempty"`
	Wiki   *Wiki   `json:"wiki,omitempty"`
	Chat   *Chat   `json:"chat,omitempty"`
	Device *Device `json:"device,omitempty"`
}

type Device struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
	// Source capabilities are transient, never part of a saved reference.
	ReadOnly    bool `json:"-"`
	Unavailable bool `json:"-"`
}

type Chat struct {
	ConversationID string `json:"conversationId"`
	Title          string `json:"title"`
}

type Skill struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	EntryID     string `json:"entryId,omitempty"`
	Description string `json:"description,omitempty"`
}

type Wiki struct {
	PageID      string `json:"pageId,omitempty"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
}

func (c *Content) Text() string {
	var text strings.Builder
	for _, part := range c.Parts {
		switch {
		case part.Skill != nil:
			text.WriteString(part.Skill.Name)
		case part.Wiki != nil:
			text.WriteString(part.Wiki.Title)
		case part.Chat != nil:
			text.WriteString(part.Chat.Title)
		case part.Device != nil:
			text.WriteString(part.Device.Name)
		default:
			text.WriteString(part.Text)
		}
	}
	return text.String()
}
