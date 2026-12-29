package asr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"clara/pkg/tool/audiocpp"
	"clara/pkg/util/httputil"
)

const LiveRate = 16000

type audioCPP struct {
	client audiocpp.Client
	stream bool
}

func audioError(err error) error {
	switch {
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, audiocpp.StatusError(http.StatusRequestTimeout)), errors.Is(err, audiocpp.StatusError(http.StatusGatewayTimeout)):
		return ErrTimeout
	case errors.Is(err, audiocpp.StatusError(http.StatusTooManyRequests)), errors.Is(err, audiocpp.StatusError(http.StatusServiceUnavailable)):
		return ErrBusy
	case errors.Is(err, audiocpp.StatusError(http.StatusRequestEntityTooLarge)):
		return ErrTooLarge
	default:
		return ErrUnavailable
	}
}

func (c *audioCPP) Recognize(ctx context.Context, audio Audio) (Result, error) {
	wav, err := inspectWAV(audio.data)
	if err != nil {
		return Result{}, err
	}
	res, err := c.upload(ctx, audio, c.stream)
	if c.stream && errors.Is(err, audiocpp.StatusError(http.StatusBadRequest)) {
		res, err = c.upload(ctx, audio, false)
	}
	if err != nil {
		return Result{}, audioError(err)
	}
	defer res.Body.Close()
	var out transcript
	if strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		out, err = readTranscript(res.Body, nil)
	} else {
		err = json.NewDecoder(res.Body).Decode(&out)
	}
	if err != nil {
		return Result{}, audioError(err)
	}
	return out.result(int64(len(wav.PCM)/2/wav.Channels), wav.SampleRate)
}

func (c *audioCPP) upload(ctx context.Context, audio Audio, stream bool) (*http.Response, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("model", c.client.Model); err != nil {
		return nil, err
	}
	if stream {
		if err := form.WriteField("stream", "true"); err != nil {
			return nil, err
		}
	}
	f, err := form.CreateFormFile("file", audio.name)
	if err != nil {
		return nil, err
	}
	if _, err := f.Write(audio.data); err != nil {
		return nil, err
	}
	if err := form.Close(); err != nil {
		return nil, err
	}
	return c.client.Request(ctx, "audio/transcriptions", form.FormDataContentType(), &body)
}

type transcript struct {
	Text   *string `json:"text"`
	Timing struct {
		Duration float64 `json:"audio_duration_ms"`
	} `json:"timing"`
}

func (t transcript) result(samples int64, rate int) (Result, error) {
	if t.Text == nil || samples <= 0 || t.Timing.Duration < 0 {
		return Result{}, ErrUnavailable
	}
	ms := t.Timing.Duration
	if ms == 0 {
		ms = float64(samples) * 1000 / float64(rate)
	}
	if ms >= math.MaxInt64-1000 {
		return Result{}, ErrUnavailable
	}
	return Result{Text: *t.Text, DurationMS: int64(math.Ceil(ms))}, nil
}

type Update struct {
	Type   string `json:"type"`
	Text   string `json:"text,omitempty"`
	Reason string `json:"reason,omitempty"`
}

func readTranscript(r io.Reader, emit func(Update) error) (transcript, error) {
	var final transcript
	err := audiocpp.ReadEvents(r, func(data []byte) (bool, error) {
		var e struct {
			transcript
			Type  string `json:"type"`
			Delta string `json:"delta"`
		}
		if err := json.Unmarshal(data, &e); err != nil {
			return false, err
		}
		switch e.Type {
		case "transcript.text.partial":
			if emit != nil && e.Text != nil {
				return false, emit(Update{Type: "partial", Text: *e.Text})
			}
		case "transcript.text.delta":
			if emit != nil {
				return false, emit(Update{Type: "delta", Text: e.Delta})
			}
		case "transcript.text.done":
			final = e.transcript
			return true, nil
		case "error":
			return false, ErrUnavailable
		}
		return false, nil
	})
	return final, err
}

// The live endpoint needs chunked HTTP/1.1 uploads while reading SSE.
var liveHTTP = func() *http.Client {
	tr := httputil.NewTransport()
	tr.Protocols = new(http.Protocols)
	tr.Protocols.SetHTTP1(true)
	return &http.Client{Transport: httputil.Wrap(tr)}
}()

var ErrOffline = errors.New("live transcription is not available")

type liveBody struct {
	io.LimitedReader
	finished chan struct{}
}

func (b *liveBody) Read(p []byte) (int, error) {
	n, err := b.LimitedReader.Read(p)
	if errors.Is(err, io.EOF) {
		close(b.finished)
	}
	return n, err
}

func Live(ctx context.Context, client audiocpp.Client, pcm io.Reader, limit int64, emit func(Update) error) (Result, error) {
	client.HTTP = liveHTTP
	path := "audio/transcriptions/live?model=" + url.QueryEscape(client.Model) + "&channels=1&sample_format=s16le&sample_rate=" + strconv.Itoa(LiveRate)
	body := &liveBody{LimitedReader: io.LimitedReader{R: pcm, N: limit}, finished: make(chan struct{})}
	res, err := client.Request(ctx, path, "application/octet-stream", body)
	if audiocpp.StreamRejected(err) {
		return Result{}, ErrOffline
	}
	if err != nil {
		return Result{}, audioError(err)
	}
	defer res.Body.Close()
	if err := emit(Update{Type: "accepted"}); err != nil {
		return Result{}, err
	}
	out, err := readTranscript(res.Body, emit)
	if err != nil {
		return Result{}, audioError(err)
	}
	select {
	case <-body.finished:
		return out.result((limit-body.N)/2, LiveRate)
	default:
		return Result{}, ErrUnavailable
	}
}
