package i18n

var simplifiedChinese = Catalog{
	EmailCodeSubject:    "Clara 邮箱变更验证码",
	EmailCodeBody:       "你的 Clara 邮箱变更验证码为 {code}，{minutes} 分钟内有效。\r\n\r\n如果你没有申请变更邮箱，请忽略此邮件。\r\n",
	EmailChangedSubject: "Clara 账号邮箱已变更",
	EmailChangedBody:    "你的 Clara 账号邮箱已变更。\r\n\r\n如果这不是你本人的操作，请联系站点管理员。\r\n",

	TelegramLinked: "已将此聊天关联到 {name}。",

	SubscriptionSubject: "Clara Cloud 订阅",
	RechargeSubject:     "Clara Cloud 充值",
}
