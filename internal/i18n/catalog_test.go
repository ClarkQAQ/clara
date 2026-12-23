package i18n

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	tagName     = regexp.MustCompile(`^[a-z]\w*(\.[a-z]\w*)+$`)
	placeholder = regexp.MustCompile(`\{[a-zA-Z_]\w*\}`)
)

func checkCatalog(base, translated Catalog) error {
	if len(base) != len(translated) {
		return fmt.Errorf("different tag counts: %d and %d", len(base), len(translated))
	}
	for tag, value := range base {
		if !tagName.MatchString(string(tag)) {
			return fmt.Errorf("invalid message tag %q", tag)
		}
		for _, text := range []string{value, translated[tag]} {
			if strings.TrimSpace(text) == "" {
				return fmt.Errorf("missing translation for %s", tag)
			}
			if strings.ContainsAny(placeholder.ReplaceAllString(text, ""), "{}") {
				return fmt.Errorf("invalid placeholder for %s", tag)
			}
		}
		want := placeholder.FindAllString(value, -1)
		got := placeholder.FindAllString(translated[tag], -1)
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(slices.Compact(want), slices.Compact(got)) {
			return fmt.Errorf("placeholders for %s: %q, want %q", tag, got, want)
		}
	}
	return nil
}

func TestCatalogConsistency(t *testing.T) {
	if err := checkCatalog(simplifiedChinese, english); err != nil {
		t.Fatal(err)
	}
	base := Catalog{TelegramLinked: "Linked to {name}"}
	for _, incomplete := range []Catalog{{}, {TelegramLinked: "Linked to {agent}"}, {TelegramLinked: "Linked"}, {TelegramLinked: "Linked to {{name}}"}} {
		if checkCatalog(base, incomplete) == nil {
			t.Fatalf("accepted incomplete translation: %v", incomplete)
		}
	}
}

func TestCatalogFallbackAndInterpolation(t *testing.T) {
	for _, messages := range []Catalog{ForLocale(""), ForLocale("fr"), ForLocale("zh-CN"), {}} {
		if got := messages.Text(SubscriptionSubject); got != "Clara Cloud 订阅" {
			t.Fatalf("expected Chinese fallback, got %q", got)
		}
	}
	if got := ForLocale("en").Text(SubscriptionSubject); got != "Clara Cloud subscription" {
		t.Fatalf("English subject: %q", got)
	}
	body := ForLocale("en").Format(EmailCodeBody, map[string]string{"code": "{minutes}", "minutes": "10"})
	if !strings.Contains(body, "{minutes}. The code is valid for 10 minutes.") {
		t.Fatalf("named arguments expanded recursively: %q", body)
	}
}
