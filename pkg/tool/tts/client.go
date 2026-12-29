package tts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"clara/pkg/tool/audio"
	"clara/pkg/tool/audiocpp"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const (
	pcmChunk          = 32 << 10
	defaultSampleRate = 24000
)

// Options overrides Breeze generation parameters. Nil fields use the
// configured defaults or the model's own sampling defaults.
type Options struct {
	Instruction       *string
	CFGScale          *float64
	Seed              *int
	Temperature       *float64
	TopK              *int
	TopP              *float64
	RepetitionPenalty *float64
	MaxNewTokens      *int
	SplitChars        *int
}

// Result reports one completed PCM stream.
type Result struct {
	SampleRate    int
	AudioBytes    int64
	AudioDuration time.Duration
	Elapsed       time.Duration
	Transport     string
}

type healthResponse struct {
	Status     string `json:"status"`
	SampleRate int    `json:"sample_rate"`
	WSPort     int    `json:"ws_port"`
}

func (c *Client) health(ctx context.Context) (healthResponse, error) {
	address := c.resolve("/health")
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return healthResponse{}, err
	}
	response, err := c.http.Do(request)
	if err != nil {
		return healthResponse{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return healthResponse{}, fmt.Errorf("%w: health returned %s", ErrUnavailable, response.Status)
	}
	var answer healthResponse
	if err := json.NewDecoder(io.LimitReader(response.Body, 16<<10)).Decode(&answer); err != nil {
		return healthResponse{}, fmt.Errorf("%w: invalid health response: %w", ErrUnavailable, err)
	}
	if !strings.EqualFold(answer.Status, "ok") {
		return healthResponse{}, fmt.Errorf("%w: health status %q", ErrUnavailable, answer.Status)
	}
	return answer, nil
}

func (c *Client) requestContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if c.timeout > 0 {
		return context.WithTimeout(ctx, c.timeout)
	}
	return context.WithCancel(ctx)
}

func (c *Client) synthesizeHTTP(ctx context.Context, alias, text string, options Options, emit pcmEmitter) (Result, error) {
	started := time.Now()
	ctx, cancel := c.requestContext(ctx)
	defer cancel()
	target, err := c.Resolve(alias)
	if err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(text) == "" {
		return Result{}, errors.New("speech text is required")
	}
	form := url.Values{
		"text":        {text},
		"voice_id":    {target},
		"instruction": {optionString(options.Instruction, c.instruction)},
		"cfg_scale":   {strconv.FormatFloat(optionFloat(options.CFGScale, c.cfgScale), 'f', -1, 64)},
		"seed":        {strconv.Itoa(optionInt(options.Seed, c.seed))},
	}
	addOptionalForm(form, options)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.resolve("/v1/audio/speech"),
		strings.NewReader(form.Encode()))
	if err != nil {
		return Result{}, err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := c.http.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		return Result{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return Result{}, responseError(response)
	}
	contentType := strings.ToLower(response.Header.Get("Content-Type"))
	if contentType != "" && !strings.HasPrefix(contentType, "audio/pcm") {
		return Result{}, fmt.Errorf("%w: unexpected content type %s", ErrUnavailable, contentType)
	}
	sampleRate := headerInt(response.Header.Get("X-Sample-Rate"), defaultSampleRate)
	format := strings.ToLower(strings.TrimSpace(response.Header.Get("X-Sample-Format")))
	if format != "" && format != "s16le" {
		return Result{}, fmt.Errorf("%w: unsupported sample format %s", ErrUnavailable, format)
	}
	audioBytes, err := c.copyPCM(ctx, response.Body, sampleRate, emit)
	if err != nil {
		return Result{}, err
	}
	return Result{
		SampleRate: sampleRate, AudioBytes: audioBytes,
		AudioDuration: audio.PCMDuration(audioBytes, sampleRate),
		Elapsed:       time.Since(started), Transport: "http",
	}, nil
}

func (c *Client) synthesizeRealtime(ctx context.Context, alias, text string, options Options, emit pcmEmitter) (Result, error) {
	started := time.Now()
	ctx, cancel := c.requestContext(ctx)
	defer cancel()
	target, err := c.Resolve(alias)
	if err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(text) == "" {
		return Result{}, errors.New("speech text is required")
	}
	address, err := c.websocketURL(ctx)
	if err != nil {
		return Result{}, err
	}
	//nolint:bodyclose // websocket.Dial owns the handshake response body.
	connection, _, err := websocket.Dial(ctx, address, &websocket.DialOptions{HTTPClient: c.http})
	if err != nil {
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		if c.explicitWS == "" && c.discovery != nil {
			c.discovery.InvalidateIf(c.httpBase.String(), func(current string) bool { return current == address })
		}
		return Result{}, fmt.Errorf("%w: websocket dial: %w", ErrUnavailable, err)
	}
	defer connection.CloseNow()
	connection.SetReadLimit(-1)

	var (
		sampleRate = defaultSampleRate
		audioBytes int64
	)
	type controlEvent struct {
		Type       string `json:"type"`
		Message    string `json:"message"`
		SampleRate int    `json:"sample_rate"`
		Format     string `json:"format"`
	}
	decodeControl := func(data []byte) (controlEvent, error) {
		var event controlEvent
		if err := json.Unmarshal(data, &event); err != nil {
			return event, fmt.Errorf("%w: invalid websocket event: %w", ErrUnavailable, err)
		}
		if format := strings.ToLower(strings.TrimSpace(event.Format)); format != "" && format != "s16le" {
			return event, fmt.Errorf("%w: unsupported sample format %s", ErrUnavailable, format)
		}
		if event.SampleRate > 0 {
			if audioBytes > 0 && event.SampleRate != sampleRate {
				return event, fmt.Errorf("%w: sample rate changed during synthesis", ErrUnavailable)
			}
			sampleRate = event.SampleRate
		}
		return event, nil
	}
	readControl := func() (string, error) {
		for {
			kind, data, err := connection.Read(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return "", ctx.Err()
				}
				return "", fmt.Errorf("%w: websocket read: %w", ErrUnavailable, err)
			}
			if kind != websocket.MessageText {
				continue
			}
			event, err := decodeControl(data)
			if err != nil {
				return "", err
			}
			switch event.Type {
			case "ready", "started", "queued", "speaking", "instruction_set", "cancelled":
				if event.Type == "ready" || event.Type == "started" {
					return event.Type, nil
				}
			case "error":
				return "", fmt.Errorf("%w: %s", ErrUnavailable, event.Message)
			case "done":
				return "done", nil
			}
		}
	}
	if _, err := readControl(); err != nil {
		return Result{}, err
	}
	start := map[string]any{
		"type":        "start",
		"voice_id":    target,
		"instruction": optionString(options.Instruction, c.instruction),
		"cfg_scale":   optionFloat(options.CFGScale, c.cfgScale),
		"seed":        optionInt(options.Seed, c.seed),
		"split_chars": optionInt(options.SplitChars, 600),
	}
	if options.Temperature != nil {
		start["temperature"] = *options.Temperature
	}
	if options.TopK != nil {
		start["top_k"] = *options.TopK
	}
	if err := wsjson.Write(ctx, connection, start); err != nil {
		return Result{}, fmt.Errorf("%w: websocket start: %w", ErrUnavailable, err)
	}
	for {
		event, err := readControl()
		if err != nil {
			return Result{}, err
		}
		if event == "started" || event == "done" {
			break
		}
	}
	if err := wsjson.Write(ctx, connection, map[string]string{"type": "end", "text": text}); err != nil {
		return Result{}, fmt.Errorf("%w: websocket text: %w", ErrUnavailable, err)
	}
	for {
		kind, data, err := connection.Read(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return Result{}, ctx.Err()
			}
			return Result{}, fmt.Errorf("%w: websocket read: %w", ErrUnavailable, err)
		}
		switch kind {
		case websocket.MessageBinary:
			audioBytes += int64(len(data))
			if c.maxAudio > 0 && audioBytes > c.maxAudio {
				return Result{}, fmt.Errorf("%w: audio exceeds configured limit", ErrUnavailable)
			}
			if emit != nil && len(data) > 0 {
				if err := emit(sampleRate, data); err != nil {
					return Result{}, err
				}
			}
		case websocket.MessageText:
			event, err := decodeControl(data)
			if err != nil {
				return Result{}, err
			}
			switch event.Type {
			case "done":
				return Result{
					SampleRate: sampleRate, AudioBytes: audioBytes,
					AudioDuration: audio.PCMDuration(audioBytes, sampleRate),
					Elapsed:       time.Since(started), Transport: "websocket",
				}, nil
			case "error":
				return Result{}, fmt.Errorf("%w: %s", ErrUnavailable, event.Message)
			}
		}
	}
}

// StreamPCM delivers complete mono s16le samples and counts only fully
// synthesized segments, including when a subsequent segment fails.
func (c *Client) StreamPCM(ctx context.Context, alias, text string, emit func(sampleRate int, pcm []byte) error) (int64, error) {
	return c.streamPCM(ctx, alias, text, emit, nil)
}

// StreamPlayback uses only explicitly configured WebSockets for Breeze and
// reports whether the listener should wait for successful completion.
func (c *Client) StreamPlayback(ctx context.Context, alias, text string, emit func(sampleRate int, pcm []byte, waitForCompletion bool) error) (int64, error) {
	output := func(wait bool) pcmEmitter {
		return func(rate int, pcm []byte) error {
			if emit == nil {
				return nil
			}
			return emit(rate, pcm, wait)
		}
	}
	return c.streamPCM(ctx, alias, text, output(false), output(true))
}

func (c *Client) streamPCM(ctx context.Context, alias, text string, emit, buffered pcmEmitter) (int64, error) {
	if !c.Enabled() {
		return 0, ErrNotConfigured
	}
	ctx, cancel := c.requestContext(ctx)
	defer cancel()
	withContext := func(output pcmEmitter) pcmEmitter {
		return func(rate int, pcm []byte) error {
			if err := ctx.Err(); err != nil || output == nil {
				return err
			}
			return output(rate, pcm)
		}
	}
	switch c.provider {
	case "audiocpp":
		id, err := c.Resolve(alias)
		if err != nil {
			return 0, err
		}
		voice := audiocpp.Voice{ID: id, Builtin: c.voices[c.SelectedAlias(alias)].Builtin}
		output := alignedPCM{emit: withContext(emit)}
		err = c.synthesis.Speak(ctx, voice, text, output.write)
		switch {
		case err == nil:
			return characterCount(text), nil
		case ctx.Err() != nil:
			return 0, ctx.Err()
		case errors.Is(err, audiocpp.StatusError(http.StatusServiceUnavailable)), errors.Is(err, audiocpp.StatusError(http.StatusTooManyRequests)):
			return 0, ErrBusy
		case errors.Is(err, audiocpp.StatusError(http.StatusGatewayTimeout)), errors.Is(err, context.DeadlineExceeded):
			return 0, context.DeadlineExceeded
		default:
			return 0, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
	case "deepseek":
		return c.streamDeepSeek(ctx, alias, text, withContext(emit))
	case "breeze":
		if buffered != nil {
			buffered = withContext(buffered)
		}
		if _, err := c.synthesizeLive(ctx, alias, text, Options{}, withContext(emit), buffered); err != nil {
			return 0, err
		}
		return characterCount(text), nil
	default:
		return 0, ErrNotConfigured
	}
}

// Retry over HTTP only before the first complete sample reaches the listener.
func (c *Client) synthesizeLive(ctx context.Context, alias, text string, options Options, emit, buffered pcmEmitter) (Result, error) {
	var realtimeErr error
	// File synthesis has no buffered playback callback and keeps WebSocket discovery.
	if buffered == nil || c.explicitWS != "" {
		delivered := false
		output := alignedPCM{emit: func(rate int, pcm []byte) error {
			delivered = true
			return emit(rate, pcm)
		}}
		result, err := c.synthesizeRealtime(ctx, alias, text, options, output.write)
		if err == nil {
			err = output.finish(result.AudioBytes)
		}
		if err == nil || delivered || errors.Is(err, ErrNotConfigured) || errors.Is(err, ErrUnknownVoice) {
			return result, err
		}
		realtimeErr = err
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if buffered != nil {
		emit = buffered
	}
	output := alignedPCM{emit: emit}
	result, err := c.synthesizeHTTP(ctx, alias, text, options, output.write)
	if err == nil {
		err = output.finish(result.AudioBytes)
	}
	if err != nil && realtimeErr != nil {
		return Result{}, fmt.Errorf("websocket failed: %w; http fallback failed: %w", realtimeErr, err)
	}
	return result, err
}

func (c *Client) websocketURL(ctx context.Context) (string, error) {
	if c.explicitWS != "" {
		return c.explicitWS, nil
	}
	if c.discovery != nil {
		if address, ok := c.discovery.GetIfPresent(c.httpBase.String()); ok {
			return address, nil
		}
	}
	health, err := c.health(ctx)
	if err != nil {
		return "", err
	}
	if health.WSPort <= 0 {
		return "", fmt.Errorf("%w: websocket is disabled", ErrUnavailable)
	}
	scheme := "ws"
	if c.httpBase.Scheme == "https" {
		scheme = "wss"
	}
	host := net.JoinHostPort(c.httpBase.Hostname(), strconv.Itoa(health.WSPort))
	address := scheme + "://" + host + "/"
	if c.discovery != nil {
		address = c.discovery.SetIfAbsent(c.httpBase.String(), address)
	}
	return address, nil
}

func (c *Client) copyPCM(ctx context.Context, body io.Reader, sampleRate int, emit pcmEmitter) (int64, error) {
	buffer := make([]byte, pcmChunk)
	var total int64
	for {
		read, readErr := body.Read(buffer)
		if read > 0 {
			total += int64(read)
			if c.maxAudio > 0 && total > c.maxAudio {
				return total, fmt.Errorf("%w: audio exceeds configured limit", ErrUnavailable)
			}
			if emit != nil {
				if err := emit(sampleRate, buffer[:read]); err != nil {
					return total, err
				}
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				return total, nil
			}
			if ctx.Err() != nil {
				return total, ctx.Err()
			}
			return total, fmt.Errorf("%w: reading audio: %w", ErrUnavailable, readErr)
		}
	}
}

func (c *Client) resolve(path string) string {
	if path == "/" {
		return c.httpBase.String()
	}
	base := *c.httpBase
	base.Path = strings.TrimRight(base.Path, "/") + path
	return base.String()
}

func responseError(response *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	message := strings.TrimSpace(string(body))
	var payload struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &payload) == nil && strings.TrimSpace(payload.Error) != "" {
		message = strings.TrimSpace(payload.Error)
	}
	if message == "" {
		message = response.Status
	}
	kind := ErrUnavailable
	switch response.StatusCode {
	case http.StatusConflict:
		kind = ErrBusy
	case http.StatusNotFound:
		kind = ErrUnknownVoice
	case http.StatusBadRequest:
		kind = ErrUnavailable
	}
	return fmt.Errorf("%w: %s", kind, message)
}

func addOptionalForm(form url.Values, options Options) {
	if options.Temperature != nil {
		form.Set("temperature", strconv.FormatFloat(*options.Temperature, 'f', -1, 64))
	}
	if options.TopK != nil {
		form.Set("top_k", strconv.Itoa(*options.TopK))
	}
	if options.TopP != nil {
		form.Set("top_p", strconv.FormatFloat(*options.TopP, 'f', -1, 64))
	}
	if options.RepetitionPenalty != nil {
		form.Set("repetition_penalty", strconv.FormatFloat(*options.RepetitionPenalty, 'f', -1, 64))
	}
	if options.MaxNewTokens != nil {
		form.Set("max_new_tokens", strconv.Itoa(*options.MaxNewTokens))
	}
	if options.SplitChars != nil {
		form.Set("split_chars", strconv.Itoa(*options.SplitChars))
	}
}

func optionString(value *string, fallback string) string {
	if value == nil {
		return fallback
	}
	return *value
}

func optionFloat(value *float64, fallback float64) float64 {
	if value == nil {
		return fallback
	}
	return *value
}

func optionInt(value *int, fallback int) int {
	if value == nil {
		return fallback
	}
	return *value
}

func headerInt(value string, fallback int) int {
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}
