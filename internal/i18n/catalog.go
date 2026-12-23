package i18n

import "strings"

const (
	English           = "en"
	SimplifiedChinese = "zh-CN"
)

type Tag string

const (
	EmailCodeSubject    Tag = "mail.emailChange.code.subject"
	EmailCodeBody       Tag = "mail.emailChange.code.body"
	EmailChangedSubject Tag = "mail.emailChange.notice.subject"
	EmailChangedBody    Tag = "mail.emailChange.notice.body"

	TelegramLinked Tag = "telegram.pairing.linked"

	SubscriptionSubject Tag = "billing.order.subscription"
	RechargeSubject     Tag = "billing.order.recharge"
)

type Catalog map[Tag]string

func ForLocale(locale string) Catalog {
	if locale == English {
		return english
	}
	return simplifiedChinese
}

func (c Catalog) Text(tag Tag) string {
	if value := c[tag]; value != "" {
		return value
	}
	return simplifiedChinese[tag]
}

func (c Catalog) Format(tag Tag, params map[string]string) string {
	pairs := make([]string, 0, 2*len(params))
	for name, value := range params {
		pairs = append(pairs, "{"+name+"}", value)
	}
	return strings.NewReplacer(pairs...).Replace(c.Text(tag))
}
