package attachments

import (
	"regexp"
	"slices"
	"strings"

	chats "clara/internal/selected/chat/cloud"
	"clara/pkg/model"
)

var LocalLink = regexp.MustCompile(`\]\(((?:local://)?/(?:outputs|files|mnt|shared)/[^\s()?#]+)\)`)

var inlineCode = regexp.MustCompile("\x60+[^\x60]*\x60+")

func RewriteFileLinks(text string, replace func(string) string) string {
	var out strings.Builder
	var fence chats.MarkdownFence
	for line := range strings.Lines(text) {
		content := chats.MarkdownLine(line)
		if fence.Read(content).Marker != "" || content == "" || !LocalLink.MatchString(line) {
			out.WriteString(line)
			continue
		}
		start := 0
		for _, span := range inlineCode.FindAllStringIndex(line, -1) {
			out.WriteString(LocalLink.ReplaceAllStringFunc(line[start:span[0]], replace))
			out.WriteString(line[span[0]:span[1]])
			start = span[1]
		}
		out.WriteString(LocalLink.ReplaceAllStringFunc(line[start:], replace))
	}
	return out.String()
}

// Update only the matching final answer. Earlier examples and tool inputs retain
// the paths that were valid when the agent used them.
func ReplyHistory(history []model.Message, before, after string) []model.Message {
	for i := len(history) - 1; i >= 0; i-- {
		msg := history[i]
		if msg.Role != model.MessageRoleAssistant {
			break
		}
		for j, part := range msg.Content {
			text, ok := model.AsMessagePart[model.TextPart](part)
			if ok && text.Text == before {
				text.Text = after
				result := slices.Clone(history)
				result[i].Content = slices.Clone(msg.Content)
				result[i].Content[j] = text
				return result
			}
		}
	}
	return history
}
