package speech

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
)

const deepSeekSegmentLimit = 10_000

func characterWeight(r rune) int64 {
	if unicode.Is(unicode.Han, r) {
		return 2
	}
	return 1
}

func characterCount(text string) int64 {
	var count int64
	for _, r := range text {
		count += characterWeight(r)
	}
	return count
}

// Even JSON-escaped text uses at most six bytes per character, leaving room
// for the fixed request fields under DeepSeek's 64 KiB body limit.
func nextSegment(text string) (string, string) {
	var count int64
	var sentence, word int
	for index, r := range text {
		count += characterWeight(r)
		if count > deepSeekSegmentLimit {
			cut := index
			if sentence > 0 {
				cut = sentence
			} else if word > 0 {
				cut = word
			}
			return text[:cut], text[cut:]
		}
		switch {
		case strings.ContainsRune("。！？；.!?;\n", r):
			sentence = index + utf8.RuneLen(r)
		case unicode.IsSpace(r), strings.ContainsRune("，、,", r):
			word = index + utf8.RuneLen(r)
		}
	}
	return text, ""
}

func (c *Client) streamDeepSeek(ctx context.Context, alias, text string, send pcmEmitter) (int64, error) {
	voiceID, err := c.Resolve(alias)
	if err != nil {
		return 0, err
	}
	var units, audioBytes int64
	emit := func(rate int, data []byte) error {
		audioBytes += int64(len(data))
		if c.maxAudio > 0 && audioBytes > c.maxAudio {
			return fmt.Errorf("%w: audio exceeds configured limit", ErrUnavailable)
		}
		return send(rate, data)
	}
	for text != "" {
		part, remaining := nextSegment(text)
		text = remaining
		if strings.TrimSpace(part) == "" {
			continue
		}
		if err := c.deepSeekSegment(ctx, voiceID, part, emit); err != nil {
			return units, err
		}
		units += characterCount(part)
	}
	if units == 0 {
		return 0, ErrNoText
	}
	return units, nil
}

func (c *Client) deepSeekSegment(ctx context.Context, voiceID, text string, emit pcmEmitter) error {
	body, err := json.Marshal(struct {
		Text           string `json:"text"`
		VoiceID        string `json:"voice_id"`
		Format         string `json:"format"`
		FilterMarkdown bool   `json:"filter_markdown"`
	}{text, voiceID, "pcm", c.filterMarkdown})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.resolve("/v1/tools/tts"), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.secret)
	response, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrUnavailable
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusBadRequest:
		return ErrNoText
	case http.StatusTooManyRequests, http.StatusServiceUnavailable:
		return ErrBusy
	case http.StatusGatewayTimeout:
		return context.DeadlineExceeded
	default:
		return ErrUnavailable
	}
	contentType, _, _ := strings.Cut(response.Header.Get("Content-Type"), ";")
	if !strings.EqualFold(strings.TrimSpace(contentType), "audio/pcm") {
		return ErrUnavailable
	}
	output := alignedPCM{emit: emit}
	n, err := c.copyPCM(ctx, response.Body, defaultSampleRate, output.write)
	if err != nil {
		return err
	}
	return output.finish(n)
}
