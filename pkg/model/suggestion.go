package model

import "context"

// SuggestionRequest lets a gateway report the route used by the foreground
// request and reuse it for a separate prediction. It belongs to one invocation.
type SuggestionRequest struct {
	Predict bool
	Route   string
}

type suggestionKey struct{}

func WithSuggestionRequest(ctx context.Context, request *SuggestionRequest) context.Context {
	return context.WithValue(ctx, suggestionKey{}, request)
}

func SuggestionRequestFrom(ctx context.Context) *SuggestionRequest {
	request, _ := ctx.Value(suggestionKey{}).(*SuggestionRequest)
	return request
}

func IsSuggestion(ctx context.Context) bool {
	request := SuggestionRequestFrom(ctx)
	return request != nil && request.Predict
}
