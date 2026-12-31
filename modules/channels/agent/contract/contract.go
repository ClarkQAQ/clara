// Package contract defines message tool identifiers shared with recovery and prompts.
package contract

import "time"

const ReportOutputPrefix = "delegation:"

const ReviewReminderText = "Check the delegated results against the latest user instructions with clara__session__answer. Report missing evidence and ask the user about unresolved decisions. Report IDs: "

const (
	FaceExpressionToolName  = "clara__face__set_expression"
	FaceExpressionEventKind = "face.expression"
	ClaraFaceAvatar         = "preset:clara/face"
	FaceExpressionDuration  = 4 * time.Second
)

const InboxReadToolName = "clara__inbox__read"

const SkipReplyToolName = "clara__message__skip_reply"
