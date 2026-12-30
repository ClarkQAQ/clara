package automation

import "strings"

func InboxSource(key string) string {
	if strings.HasPrefix(key, "imap:") {
		return "imap"
	}
	if strings.HasPrefix(key, "manual:") {
		return "manual"
	}
	return "http"
}
