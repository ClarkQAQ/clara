package completions

import (
	"io"
	"strings"
	"testing"

	openai "clara/pkg/model/internal/wire"
	"clara/pkg/model/relay/internal/models"
	"github.com/stretchr/testify/require"
)

func TestConvertedStreamKeepsLargeFragmentedArguments(t *testing.T) {
	const mib = 1 << 20
	padding := ":" + strings.Repeat(" ", mib) + "\n\n"
	fragment := strings.Repeat("x", mib)
	var readers []io.Reader
	for range 65 {
		readers = append(readers, strings.NewReader(padding))
	}
	add := func(frame string) { readers = append(readers, strings.NewReader("data: "+frame+"\n\n")) }
	add(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c","type":"function","function":{"name":"f","arguments":"{\"code\":\""}}]}}]}`)
	for range 8 {
		add(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"` + fragment + `"}}]}}]}`)
	}
	add(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"}"}}]},"finish_reason":"tool_calls"}]}`)
	add("[DONE]")
	s := &stream{decoder: openai.NewEventDecoder(io.NopCloser(io.MultiReader(readers...))), response: &models.Response{}, calls: make(map[int]*toolCallState)}
	defer s.Close()
	for {
		event, err := s.Next(t.Context())
		require.NoError(t, err)
		require.NoError(t, event.Err)
		if event.Type != models.StreamCompleted {
			continue
		}
		calls := event.Response.Message.ToolCalls()
		require.Len(t, calls, 1)
		value := calls[0].Arguments
		require.Equal(t, 8*mib+len(`{"code":""}`), len(value))
		require.True(t, strings.HasPrefix(value, `{"code":"x`) && strings.HasSuffix(value, `x"}`))
		return
	}
}
