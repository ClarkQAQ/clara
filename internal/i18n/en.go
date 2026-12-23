package i18n

var english = Catalog{
	EmailCodeSubject:    "Clara email change verification code",
	EmailCodeBody:       "Your Clara email change verification code is {code}. The code is valid for {minutes} minutes.\r\n\r\nIf you did not request this change, you can ignore this email.\r\n",
	EmailChangedSubject: "Clara account email address changed",
	EmailChangedBody:    "The email address on your Clara account has changed.\r\n\r\nContact the site administrator if you did not make this change.\r\n",

	TelegramLinked: "Linked this chat to {name}.",

	SubscriptionSubject: "Clara Cloud subscription",
	RechargeSubject:     "Clara Cloud recharge",
}
