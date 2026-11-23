package speech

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

	"github.com/gorilla/websocket"
)

const (
	pcmChunk          = 32 << 10
	defaultSampleRate = 24000
)

// Options overrides Breeze generation parameters. Nil fields use Clara's
// deployment defaults or the model's own sampling defaults.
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

// Status is the account-facing availability of speech.
type Status struct {
	Enabled   bool
	Available bool
	Realtime  bool
	Error     string
}

// Check probes the configured Breeze instance without failing the caller.
func (c *Client) Check(ctx context.Context) Status {
	status := Status{Enabled: c != nil && c.Enabled()}
	if c == nil {
		return status
	}
	if c.configErr != nil {
		status.Error = c.configErr.Error()
		return status
	}
	if !c.Enabled() {
		return status
	}
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	health, err := c.health(probe)
	if err != nil {
		status.Error = err.Error()
		return status
	}
	status.Available = strings.EqualFold(health.Status, "ok")
	// HTTP streaming can carry live speech when the WebSocket port is not
	// exposed, so realtime is available whenever the HTTP health probe works.
	status.Realtime = status.Available
	if !status.Available {
		status.Error = "Breeze TTS is not ready"
	}
	return status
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
		return healthResponse{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return healthResponse{}, fmt.Errorf("%w: health returned %s", ErrUnavailable, response.Status)
	}
	var answer healthResponse
	if err := json.NewDecoder(io.LimitReader(response.Body, 16<<10)).Decode(&answer); err != nil {
		return healthResponse{}, fmt.Errorf("%w: invalid health response: %v", ErrUnavailable, err)
	}
	if !strings.EqualFold(answer.Status, "ok") {
		return healthResponse{}, fmt.Errorf("%w: health status %q", ErrUnavailable, answer.Status)
	}
	return answer, nil
}

// SynthesizeHTTP streams one complete text through Breeze's HTTP endpoint.
func (c *Client) SynthesizeHTTP(ctx context.Context, alias, text string, options Options, emit func([]byte) error) (Result, error) {
	return c.synthesizeHTTP(ctx, alias, text, options, bytesOnly(emit))
}

func (c *Client) synthesizeHTTP(ctx context.Context, alias, text string, options Options, emit pcmEmitter) (Result, error) {
	started := time.Now()
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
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
		return Result{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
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
		AudioDuration: PCMDuration(audioBytes, sampleRate),
		Elapsed:       time.Since(started), Transport: "http",
	}, nil
}

// SynthesizeRealtime feeds one finished sentence through Breeze's WebSocket
// endpoint. The caller serializes sentences to preserve playback order.
func (c *Client) SynthesizeRealtime(ctx context.Context, alias, text string, options Options, emit func([]byte) error) (Result, error) {
	return c.synthesizeRealtime(ctx, alias, text, options, bytesOnly(emit), false)
}

func (c *Client) synthesizeRealtime(ctx context.Context, alias, text string, options Options, emit pcmEmitter, validatePCM bool) (Result, error) {
	started := time.Now()
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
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
	dialer := *websocket.DefaultDialer
	dialer.HandshakeTimeout = 10 * time.Second
	connection, _, err := dialer.DialContext(ctx, address, nil)
	if err != nil {
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		if c.discoveredWS != nil {
			c.discoveredWS.InvalidateIf(struct{}{}, func(current string) bool { return current == address })
		}
		return Result{}, fmt.Errorf("%w: websocket dial: %v", ErrUnavailable, err)
	}
	defer connection.Close()
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-ctx.Done():
			_ = connection.Close()
		case <-stop:
		}
	}()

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
	decodeControl := func(data []byte, readAudioMetadata bool) (controlEvent, error) {
		var event controlEvent
		if err := json.Unmarshal(data, &event); err != nil {
			return event, fmt.Errorf("%w: invalid websocket event: %v", ErrUnavailable, err)
		}
		if !readAudioMetadata {
			return event, nil
		}
		if format := strings.ToLower(strings.TrimSpace(event.Format)); validatePCM && format != "" && format != "s16le" {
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
			kind, data, err := connection.ReadMessage()
			if err != nil {
				if ctx.Err() != nil {
					return "", ctx.Err()
				}
				return "", fmt.Errorf("%w: websocket read: %v", ErrUnavailable, err)
			}
			if kind != websocket.TextMessage {
				continue
			}
			event, err := decodeControl(data, true)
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
	if err := connection.WriteJSON(start); err != nil {
		return Result{}, fmt.Errorf("%w: websocket start: %v", ErrUnavailable, err)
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
	if err := connection.WriteJSON(map[string]string{"type": "end", "text": text}); err != nil {
		return Result{}, fmt.Errorf("%w: websocket text: %v", ErrUnavailable, err)
	}
	for {
		kind, data, err := connection.ReadMessage()
		if err != nil {
			if ctx.Err() != nil {
				return Result{}, ctx.Err()
			}
			return Result{}, fmt.Errorf("%w: websocket read: %v", ErrUnavailable, err)
		}
		switch kind {
		case websocket.BinaryMessage:
			audioBytes += int64(len(data))
			if c.maxAudio > 0 && audioBytes > c.maxAudio {
				return Result{}, fmt.Errorf("%w: audio exceeds configured limit", ErrUnavailable)
			}
			if emit != nil && len(data) > 0 {
				if err := emit(sampleRate, data); err != nil {
					return Result{}, err
				}
			}
		case websocket.TextMessage:
			event, err := decodeControl(data, validatePCM)
			if err != nil {
				return Result{}, err
			}
			switch event.Type {
			case "done":
				return Result{
					SampleRate: sampleRate, AudioBytes: audioBytes,
					AudioDuration: PCMDuration(audioBytes, sampleRate),
					Elapsed:       time.Since(started), Transport: "websocket",
				}, nil
			case "error":
				return Result{}, fmt.Errorf("%w: %s", ErrUnavailable, event.Message)
			}
		}
	}
}

// SynthesizeLive prefers the low-latency WebSocket but falls back to HTTP
// before any audio has been delivered. A stream that fails after playback has
// begun is returned as an error so two different renderings never overlap.
func (c *Client) SynthesizeLive(ctx context.Context, alias, text string, options Options, emit func([]byte) error) (Result, error) {
	return c.synthesizeLive(ctx, alias, text, options, bytesOnly(emit), false)
}

// StreamPCM delivers complete mono s16le samples at the negotiated sample rate.
// The callback must copy any PCM bytes it keeps after returning.
func (c *Client) StreamPCM(ctx context.Context, alias, text string, options Options, emit func(sampleRate int, pcm []byte) error) error {
	if !c.Enabled() {
		return ErrNotConfigured
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	_, err := c.synthesizeLive(ctx, alias, text, options, func(sampleRate int, pcm []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if emit != nil {
			return emit(sampleRate, pcm)
		}
		return nil
	}, true)
	return err
}

func (c *Client) synthesizeLive(ctx context.Context, alias, text string, options Options, emit pcmEmitter, alignSamples bool) (Result, error) {
	delivered := false
	send := func(sampleRate int, chunk []byte) error {
		delivered = true
		if emit != nil {
			return emit(sampleRate, chunk)
		}
		return nil
	}
	synthesize := func(attempt func(pcmEmitter) (Result, error)) (Result, error) {
		if !alignSamples {
			return attempt(send)
		}
		output := alignedPCM{emit: send}
		result, err := attempt(output.write)
		if err == nil {
			err = output.finish(result.AudioBytes)
		}
		return result, err
	}
	realtime, realtimeErr := synthesize(func(emit pcmEmitter) (Result, error) {
		return c.synthesizeRealtime(ctx, alias, text, options, emit, alignSamples)
	})
	if realtimeErr == nil && realtime.AudioBytes > 0 {
		return realtime, nil
	}
	if delivered || errors.Is(realtimeErr, ErrNotConfigured) || errors.Is(realtimeErr, ErrUnknownVoice) {
		return Result{}, realtimeErr
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	fallback, fallbackErr := synthesize(func(emit pcmEmitter) (Result, error) {
		return c.synthesizeHTTP(ctx, alias, text, options, emit)
	})
	if fallbackErr != nil {
		if realtimeErr == nil {
			return Result{}, fallbackErr
		}
		return Result{}, fmt.Errorf("websocket failed: %v; http fallback failed: %w", realtimeErr, fallbackErr)
	}
	return fallback, nil
}

func (c *Client) websocketURL(ctx context.Context) (string, error) {
	if c.explicitWS != "" {
		return c.explicitWS, nil
	}
	if address, ok := c.discoveredWS.GetIfPresent(struct{}{}); ok {
		return address, nil
	}
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	health, err := c.health(probe)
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
	return c.discoveredWS.SetIfAbsent(struct{}{}, scheme+"://"+host+"/"), nil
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
			return total, fmt.Errorf("%w: reading audio: %v", ErrUnavailable, readErr)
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

func newHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout}
}
