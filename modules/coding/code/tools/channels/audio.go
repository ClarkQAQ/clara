package channels

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"clara/internal/selected/media/cloud"
	"clara/internal/selected/settings/code"
	"clara/pkg/tool"
	"clara/pkg/tool/asr"
	"clara/pkg/tool/audio"
	"clara/pkg/tool/media"
	"clara/pkg/tool/tts"
)

func asrConfig(ch *setting.Channel, timeout time.Duration) asr.Config {
	return asr.Config{Endpoint: ch.Endpoint, Provider: ch.Provider, Secret: ch.APIKey, Model: ch.Model, Timeout: timeout}
}

func speechConfig(ch *setting.Channel, timeout time.Duration) tts.Config {
	c := tts.Config{Endpoint: ch.Endpoint, Provider: ch.Provider, Secret: ch.APIKey, Model: ch.Model,
		Discovery: mediaconfig.SpeechAddresses()}
	c.Voice.RequestTimeout = timeout
	if ch.Provider == "deepseek" && c.Endpoint == "" {
		c.Endpoint = "https://api.deepseek.com"
	}
	return c
}

func (w workspace) asr(ch *setting.Channel) tool.Tool {
	timeout := w.catalog.timeout(ch, w.catalog.cloud.ASRTimeout)
	return tool.Func(tool.Definition{Name: media.ASRName, Timeout: timeout, Description: "Transcribe 16-bit PCM WAV or Ogg Opus. Returns text and duration in milliseconds.", Effects: []tool.Effect{tool.EffectRead, tool.EffectNetwork}, ParallelSafe: true, OutputSchema: tool.ResultSchema[asr.Result]()}, func(ctx context.Context, in media.ASRInput) (tool.Result, error) {
		name, data, err := w.read(ctx, in.Path)
		if err != nil {
			return tool.Result{}, err
		}
		if ch == nil {
			out, err := w.call(ctx, media.ASRName, media.ASRInput{Path: name}, data)
			return out.Output, err
		}
		recognizer, err := asr.New(ctx, asrConfig(ch, timeout))
		if err != nil {
			return tool.Result{}, err
		}
		var result asr.Result
		var text strings.Builder
		err = asr.Segments(ctx, ch.Provider, data, mediaconfig.ASRBytes, mediaconfig.ASRSeconds, func(audio asr.Audio, offset int64) error {
			part, err := recognizer.Recognize(ctx, audio)
			if err != nil {
				return fmt.Errorf("transcription stopped at %d ms: %w", offset, err)
			}
			text.WriteString(part.Text)
			result.DurationMS += part.DurationMS
			return nil
		})
		if err != nil {
			return tool.Result{}, err
		}
		result.Text = text.String()
		return tool.JSONResult(result)
	})
}

func (w workspace) speech(ch *setting.Channel) tool.Tool {
	desc := "Generate speech and return the saved local WAV path."
	if ch == nil {
		desc += " Available voices: " + strings.Join(w.catalog.cloud.Voices, ", ")
	}
	timeout := w.catalog.timeout(ch, w.catalog.cloud.SpeechTimeout)
	return tool.Func(tool.Definition{Name: media.SpeechName, Timeout: timeout, Description: desc, Effects: []tool.Effect{tool.EffectNetwork, tool.EffectWrite}, OutputSchema: tool.TextSchema()}, func(ctx context.Context, in media.SpeechInput) (tool.Result, error) {
		if strings.TrimSpace(in.Text) == "" {
			return tool.ErrorResult("Speech text is required."), nil
		}
		var wav []byte
		var err error
		if ch == nil {
			out, callErr := w.call(ctx, media.SpeechName, in, nil)
			wav, err = out.File, callErr
		} else {
			wav, err = localSpeech(ctx, ch, in, timeout)
		}
		if err != nil {
			return tool.Result{}, err
		}
		path, err := w.save(ctx, "speech-*.wav", wav)
		return tool.TextResult(path), err
	})
}

func localSpeech(ctx context.Context, ch *setting.Channel, in media.SpeechInput, timeout time.Duration) ([]byte, error) {
	c := speechConfig(ch, timeout)
	id := in.Voice
	switch ch.Provider {
	case "audiocpp":
	case "deepseek":
		if c.Secret == "" {
			return nil, errors.New("DeepSeek speech requires an API key")
		}
		id = cmp.Or(id, "stella")
	case "breeze":
		if id == "" {
			return nil, errors.New("a voice ID is required for Breeze")
		}
	default:
		return nil, fmt.Errorf("unknown speech provider %q", ch.Provider)
	}
	c.Voice.Voices = []audio.Voice{{Alias: "default", ID: id}}
	client := tts.New(c)
	if !client.Enabled() {
		return nil, fmt.Errorf("invalid speech channel: %s", client.Error())
	}
	var pcm bytes.Buffer
	var rate int
	_, err := client.StreamPCM(ctx, "default", in.Text, func(r int, chunk []byte) error {
		if rate != 0 && rate != r {
			return tts.ErrUnavailable
		}
		rate = r
		_, err := pcm.Write(chunk)
		return err
	})
	if err != nil {
		return nil, err
	}
	return audio.EncodeWAV(pcm.Bytes(), rate)
}
