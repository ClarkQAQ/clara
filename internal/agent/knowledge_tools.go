package agent

import (
	"crypto/sha256"
	"fmt"
)

const (
	knowledgeReadPageTool    = "knowledge_read_page"
	knowledgeEditPageTool    = "knowledge_edit_page"
	knowledgeManageSpaceTool = "knowledge_manage_space"
	knowledgeManagePageTool  = "knowledge_manage_page"
	knowledgeUnavailable     = "This knowledge source is unavailable for this turn."
)

func knowledgePageURL(spaceID, pageID string) string {
	return "/spaces/" + spaceID + "/pages/" + pageID
}

func knowledgeEditID(turn, callID string) string {
	return fmt.Sprintf("agent-%x", sha256.Sum256([]byte(turn+"\x00"+callID)))
}

func knowledgeWriteTool(name string) bool {
	return name == knowledgeEditPageTool || name == knowledgeManageSpaceTool || name == knowledgeManagePageTool
}

func isKnowledgeTool(name string) bool {
	switch name {
	case "knowledge_search", "knowledge_list_spaces", "knowledge_get_space", "knowledge_list_pages", "knowledge_list_trash", knowledgeReadPageTool:
		return true
	default:
		return knowledgeWriteTool(name)
	}
}
