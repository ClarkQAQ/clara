package events

import (
	"errors"

	"clara/internal/apperror"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/prompts"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
)

var FoldNotice = prompts.MustRender("context-folded", nil)

func FoldedHistory(history []model.Message) ([]model.Message, error) {
	folded, err := prompt.FoldHistory(history, FoldNotice)
	switch {
	case errors.Is(err, prompt.ErrFoldEmpty):
		return nil, apperror.Wrap(host.ErrInvalid, "context_fold_empty", "There is no complete exchange to fold", nil)
	case errors.Is(err, prompt.ErrFoldPendingTools):
		return nil, apperror.Wrap(host.ErrInvalid, "context_fold_pending_tools", "Unfinished tool calls prevent folding the context", nil)
	}
	return folded, err
}
