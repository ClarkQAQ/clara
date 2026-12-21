package audiocpp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"clara/pkg/tool/audio"
)

type Voice struct {
	ID      string
	Builtin bool
}

type Format struct {
	SampleRate, Channels int
}

// Synthesis holds the negotiated format for consecutive segments of one utterance.
type Synthesis struct {
	Client        Client
	Format        Format
	MaxAudioBytes int64
	streaming     bool
	disableRetry  bool
	checked       bool
}

func (s *Synthesis) Speak(ctx context.Context, voice Voice, text string, emit func(int, []byte) error) error {
	if !s.checked {
		model := s.Client.Lookup(ctx, "tts")
		s.streaming = model.Mode == "streaming"
		s.disableRetry = s.streaming && model.Family == "voxcpm2"
		s.checked = true
	}
	stream := s.streaming && (voice.Builtin || s.Format.SampleRate > 0 && s.Format.Channels > 0)
	res, err := s.request(ctx, voice, text, stream)
	if stream && StreamRejected(err) {
		s.streaming = false
		stream = false
		res, err = s.request(ctx, voice, text, false)
	}
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var total int64
	deliver := func(data []byte, wav bool) error {
		buf := audio.WAV{PCM: data, SampleRate: s.Format.SampleRate, Channels: s.Format.Channels}
		if wav {
			var err error
			buf, err = audio.InspectWAV(data)
			if err != nil {
				return err
			}
		}
		if buf.SampleRate <= 0 || (buf.Channels != 1 && buf.Channels != 2) || len(buf.PCM)%(2*buf.Channels) != 0 {
			return errors.New("audio.cpp: invalid PCM format")
		}
		if len(buf.PCM) == 0 {
			return nil
		}
		format := Format{buf.SampleRate, buf.Channels}
		if total > 0 && s.Format != format {
			return errors.New("audio.cpp: format changed during synthesis")
		}
		s.Format = format
		total += int64(len(buf.PCM))
		if s.MaxAudioBytes > 0 && total > s.MaxAudioBytes {
			return errors.New("audio.cpp: audio exceeds configured size")
		}
		return emit(buf.SampleRate, buf.Mono())
	}
	contentType, _, _ := strings.Cut(res.Header.Get("Content-Type"), ";")
	switch {
	case stream && contentType == "text/event-stream":
		err = ReadEvents(res.Body, func(data []byte) (bool, error) {
			var frame struct {
				Type  string `json:"type"`
				Audio []byte `json:"audio"`
				Event struct {
					Audio []byte `json:"audio"`
				} `json:"event"`
			}
			if err := json.Unmarshal(data, &frame); err != nil {
				return false, err
			}
			switch frame.Type {
			case "task.stream.event":
				if len(frame.Event.Audio) > 0 {
					return false, deliver(frame.Event.Audio, true)
				}
			case "task.stream.done":
				if total == 0 {
					var done struct {
						Result struct {
							Audio []byte `json:"audio"`
						} `json:"result"`
					}
					if err := json.Unmarshal(data, &done); err != nil {
						return false, err
					}
					return true, deliver(done.Result.Audio, true)
				}
				return true, nil
			case "speech.audio.delta":
				return false, deliver(frame.Audio, false)
			case "speech.audio.done":
				return true, nil
			case "error":
				return false, errors.New("audio.cpp: upstream synthesis failed")
			}
			return false, nil
		})
	case voice.Builtin && contentType == "application/json":
		var result struct {
			Audio []byte `json:"audio"`
		}
		err = json.NewDecoder(res.Body).Decode(&result)
		if err == nil {
			err = deliver(result.Audio, true)
		}
	case contentType == "audio/wav" || contentType == "audio/x-wav":
		var reader io.Reader = res.Body
		// audiocpp_server writes a 44-byte PCM16 WAV header.
		if s.MaxAudioBytes > 0 && s.MaxAudioBytes < 1<<32 {
			reader = io.LimitReader(reader, s.MaxAudioBytes+44+1)
		}
		var data []byte
		data, err = io.ReadAll(reader)
		if err == nil {
			err = deliver(data, true)
		}
	default:
		return fmt.Errorf("audio.cpp: unexpected synthesis response %q", contentType)
	}
	if err != nil {
		return err
	}
	if total == 0 {
		return errors.New("audio.cpp: empty synthesis result")
	}
	return nil
}

func (s *Synthesis) request(ctx context.Context, voice Voice, text string, stream bool) (*http.Response, error) {
	path := "audio/speech"
	body := map[string]any{"model": s.Client.Model}
	request := body
	if voice.Builtin {
		path = "tasks/run"
		request = map[string]any{"text": text, "voice_id": voice.ID}
		body["request"] = request
		if stream {
			path = "tasks/stream"
		}
	} else {
		body["input"] = text
		if voice.ID != "" {
			body["voice"] = voice.ID
		}
		if stream {
			body["response_format"] = "pcm"
		}
	}
	if stream {
		body["stream_format"] = "sse"
	}
	if s.disableRetry {
		// A streaming VoxCPM2 session requires this even when the HTTP
		// response is a single WAV used to learn the preset's format.
		request["options"] = map[string]bool{"retry_badcase": false}
	}
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return s.Client.Request(ctx, path, "application/json", bytes.NewReader(data))
}
