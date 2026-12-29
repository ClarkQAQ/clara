package audio

import (
	"regexp"
	"time"
	"unicode"
)

type VoiceConfig struct {
	SampleRate     uint32        `json:"sample_rate,omitempty"`
	Channels       uint32        `json:"channels,omitempty"`
	Voices         []Voice       `json:"voices"`
	DefaultVoice   string        `json:"default_voice"`
	Instruction    string        `json:"instruction"`
	CFGScale       float64       `json:"cfg_scale"`
	Seed           int           `json:"seed"`
	RequestTimeout time.Duration `json:"request_timeout_ns,omitempty"`
	MaxAudioBytes  int64         `json:"max_audio_bytes"`
}

type Voice struct {
	Builtin bool   `json:"builtin,omitempty"`
	Alias   string `json:"alias"`
	ID      string `json:"id"`
}

func (v Voice) ValidFor(provider string) bool {
	if provider == "audiocpp" {
		return !v.Builtin || v.ID != ""
	}
	return !v.Builtin && ValidVoiceID(v.ID)
}

var voiceID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func ValidVoiceID(id string) bool {
	return voiceID.MatchString(id)
}

func ValidVoiceAlias(alias string) bool {
	count := 0
	for _, character := range alias {
		if !unicode.IsLetter(character) &&
			!unicode.IsNumber(character) &&
			!unicode.IsMark(character) &&
			character != '_' &&
			character != '-' {
			return false
		}
		count++
		if count > 64 {
			return false
		}
	}
	return count > 0
}
