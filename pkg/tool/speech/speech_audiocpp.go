package speech

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"clara/pkg/tool/audio"
	"clara/pkg/tool/audiocpp"
)

// AudioCPPConfig maps aliases to native speakers or server presets.
type AudioCPPConfig struct {
	BaseURL, Model, Default string
	Voices                  map[string]audiocpp.Voice
	Format                  audiocpp.Format
	MaxAudioBytes           int64
	HTTPClient              HTTPDoer
}

type AudioCPP struct{ config AudioCPPConfig }

func NewAudioCPP(config AudioCPPConfig) (*AudioCPP, error) {
	config.BaseURL = strings.TrimSpace(config.BaseURL)
	config.Model = strings.TrimSpace(config.Model)
	if config.BaseURL == "" || config.Model == "" {
		return nil, errors.New("audio.cpp: base URL and model are required")
	}
	if len(config.Voices) == 0 {
		config.Voices = map[string]audiocpp.Voice{"default": {}}
	}
	if (config.Format.SampleRate == 0) != (config.Format.Channels == 0) || config.Format.SampleRate < 0 || config.Format.Channels < 0 || config.Format.Channels > 2 {
		return nil, errors.New("audio.cpp: expected a sample rate and one or two channels")
	}
	for name, voice := range config.Voices {
		if name == "" || voice.Builtin && voice.ID == "" {
			return nil, errors.New("audio.cpp: a voice name and a native speaker ID for built-in voices are required")
		}
	}
	config.Voices = maps.Clone(config.Voices)
	c := &AudioCPP{config: config}
	if c.config.Default == "" {
		c.config.Default = c.Voices()[0]
	}
	if _, ok := config.Voices[c.config.Default]; !ok {
		return nil, errors.New("audio.cpp: unknown default voice")
	}
	return c, nil
}

func (c *AudioCPP) Voices() []string { return slices.Sorted(maps.Keys(c.config.Voices)) }

func (c *AudioCPP) Synthesize(ctx context.Context, request Request) (Audio, error) {
	cfg := c.config
	alias := request.Voice
	if alias == "" {
		alias = cfg.Default
	}
	voice, ok := cfg.Voices[alias]
	if !ok {
		return Audio{}, fmt.Errorf("audio.cpp: unknown voice %q", alias)
	}
	s := audiocpp.Synthesis{Client: audiocpp.Client{Endpoint: cfg.BaseURL, Model: cfg.Model, HTTP: cfg.HTTPClient}, Format: cfg.Format, MaxAudioBytes: cfg.MaxAudioBytes}
	var pcm bytes.Buffer
	err := s.Speak(ctx, voice, request.Text, func(_ int, chunk []byte) error {
		_, err := pcm.Write(chunk)
		return err
	})
	if err != nil {
		return Audio{}, err
	}
	wav, err := audio.PCM16WAV(pcm.Bytes(), s.Format.SampleRate, 1)
	if err != nil {
		return Audio{}, err
	}
	return Audio{Data: wav, MIME: "audio/wav", SampleRate: s.Format.SampleRate, Channels: 1}, nil
}
