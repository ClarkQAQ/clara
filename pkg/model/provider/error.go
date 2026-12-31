package provider

import (
	yuzu "clara/pkg/model"
	openai "clara/pkg/model/internal/wire"
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

var (
	contextLengthPattern    = regexp.MustCompile(`maximum context length (?:is|of) (\d+) tokens.*?(?:resulted in|requested) ~?(\d+) tokens`)
	inputLengthRangePattern = regexp.MustCompile(`Range of input length should be \[\d+,\s*(\d+)\]`)
	inputTooLongPattern     = regexp.MustCompile(`Input too long:\s*(\d+)\s*input tokens,\s*limit is\s*(\d+)`)
)

func toProviderErr(err error) error {
	if apiErr, ok := errors.AsType[*openai.Error](err); ok {
		message := toProviderErrMessage(apiErr)
		providerErr := &yuzu.ProviderError{
			Title:           cmp.Or(yuzu.ErrorTitleForStatusCode(apiErr.StatusCode), "provider request failed"),
			Message:         message,
			Cause:           apiErr,
			URL:             apiErr.Request.URL.String(),
			StatusCode:      apiErr.StatusCode,
			Code:            cmp.Or(apiErr.Code, apiErr.Type),
			RequestBody:     apiErr.DumpRequest(true),
			ResponseHeaders: toHeaderMap(apiErr.Response.Header),
			ResponseBody:    apiErr.DumpResponse(true),
		}

		parseContextTooLargeError(message, providerErr)

		return providerErr
	}

	// Mid-stream SSE error events surface as *openai.StreamError, not
	// *openai.Error, so they need their own classification path.
	if streamErr, ok := errors.AsType[*openai.StreamError](err); ok {
		return toProviderErrFromStreamError(streamErr)
	}

	// Wrap transient transport failures so `.IsRetryable()` works.
	return yuzu.WrapTransportError(err)
}

// streamErrorEnvelope mirrors the OpenAI-standard error envelope
// (`{"error": {"code", "message", "type"}}`) that arrives as an in-band
// SSE event on stream failure.
type streamErrorEnvelope struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error"`
}

func toProviderErrFromStreamError(streamErr *openai.StreamError) *yuzu.ProviderError {
	var envelope streamErrorEnvelope
	_ = json.Unmarshal(streamErr.Event.Data, &envelope) // best-effort; falls back to the raw message on parse failure.

	errType := cmp.Or(envelope.Error.Type, envelope.Error.Code)

	err := &yuzu.ProviderError{
		Title:          "stream error",
		Message:        cmp.Or(envelope.Error.Message, streamErr.Message),
		Cause:          streamErr,
		ResponseBody:   streamErr.Event.Data,
		TransientError: yuzu.TransientStreamErrorTypes[errType],
		Code:           cmp.Or(envelope.Error.Code, envelope.Error.Type),
	}
	parseContextTooLargeError(err.Message, err)
	return err
}

func parseContextTooLargeError(message string, providerErr *yuzu.ProviderError) {
	if !yuzu.IsContextOverflow(providerErr.StatusCode, providerErr.Code, message) {
		return
	}
	providerErr.ContextTooLargeErr = true
	if matches := contextLengthPattern.FindStringSubmatch(message); matches != nil {
		providerErr.ContextMaxTokens, _ = strconv.Atoi(matches[1])
		providerErr.ContextUsedTokens, _ = strconv.Atoi(matches[2])
		return
	}
	if matches := inputLengthRangePattern.FindStringSubmatch(message); matches != nil {
		providerErr.ContextMaxTokens, _ = strconv.Atoi(matches[1])
		return
	}
	if matches := inputTooLongPattern.FindStringSubmatch(message); matches != nil {
		providerErr.ContextUsedTokens, _ = strconv.Atoi(matches[1])
		providerErr.ContextMaxTokens, _ = strconv.Atoi(matches[2])
	}
}

func toProviderErrMessage(apiErr *openai.Error) string {
	if apiErr.Message != "" {
		return apiErr.Message
	}

	// Some OpenAI-compatible providers send an error envelope the client cannot
	// parse, so fall back to the raw response body.
	data, _ := io.ReadAll(apiErr.Response.Body)
	return string(data)
}

func toHeaderMap(in http.Header) (out map[string]string) {
	out = make(map[string]string, len(in))
	for k, v := range in {
		if l := len(v); l > 0 {
			out[strings.ToLower(k)] = v[l-1]
		}
	}
	return out
}
