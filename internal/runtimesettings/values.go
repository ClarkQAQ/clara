package runtimesettings

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode"

	"clara/internal/apperror"
)

var (
	ErrConflict = apperror.New("settings_changed", "Settings changed. Reload and try again.")
	ErrInvalid  = apperror.New("settings_invalid", "Invalid settings")
)

type Values struct {
	Overrides Limits  `json:"limit_overrides,omitzero"`
	Revision  int64   `json:"revision"`
	Account   Account `json:"account"`
	Agent     Agent   `json:"agent"`
	Storage   Storage `json:"storage"`
}

type Account struct {
	Registration   bool           `json:"registration"`
	SSHEnabled     bool           `json:"ssh_enabled"`
	NostrAdmission NostrAdmission `json:"nostr_admission,omitempty"`
}

type NostrAdmission int32

const (
	NostrAdmissionOff NostrAdmission = iota
	NostrAdmissionCustodied
	NostrAdmissionPhoneVerified
)

type Agent struct {
	MaxConcurrentTurns   int           `json:"max_concurrent_turns"`
	QuotaConcurrentTurns int           `json:"quota_concurrent_turns"`
	TickEnabled          bool          `json:"tick_enabled"`
	TickInterval         time.Duration `json:"tick_interval_ns"`
}

type Storage struct {
	MaxFileBytes   int64         `json:"max_file_bytes"`
	TrashRetention time.Duration `json:"trash_retention_ns"`
}

type Speech struct {
	SampleRate     uint32        `json:"sample_rate,omitempty"`
	Channels       uint32        `json:"channels,omitempty"`
	Voices         []Voice       `json:"voices"`
	DefaultVoice   string        `json:"default_voice"`
	Instruction    string        `json:"instruction"`
	CFGScale       float64       `json:"cfg_scale"`
	Seed           int           `json:"seed"`
	RequestTimeout time.Duration `json:"request_timeout_ns"`
	MaxAudioBytes  int64         `json:"max_audio_bytes"`
}

type Voice struct {
	Builtin bool   `json:"builtin,omitempty"`
	Alias   string `json:"alias"`
	ID      string `json:"id"`
}

const defaultSpeechInstruction = "Speak clearly and naturally."

func Defaults() Values {
	return Values{
		Account: Account{Registration: true},
		Agent: Agent{
			MaxConcurrentTurns:   8,
			QuotaConcurrentTurns: 4,
			TickEnabled:          true,
			TickInterval:         2 * time.Hour,
		},
		Storage: Storage{
			MaxFileBytes:   128 << 20,
			TrashRetention: 7 * 24 * time.Hour,
		},
	}
}

func DefaultSpeech() Speech {
	return Speech{
		Instruction:    defaultSpeechInstruction,
		CFGScale:       1,
		Seed:           42,
		RequestTimeout: 10 * time.Minute,
		MaxAudioBytes:  256 << 20,
	}
}

func (v *Values) normalize() error {
	if err := v.Overrides.Apply(v.Overrides.Entries()); err != nil {
		return err
	}
	for _, rule := range []struct {
		invalid bool
		reason  string
		message string
	}{
		{v.Account.NostrAdmission < NostrAdmissionOff || v.Account.NostrAdmission > NostrAdmissionPhoneVerified, "settings_nostr_admission_invalid", "Invalid Nostr admission requirement"},
		{v.Agent.MaxConcurrentTurns < 1, "settings_site_concurrency_invalid", "Site concurrent turn limit must be at least 1"},
		{v.Agent.QuotaConcurrentTurns < 0, "settings_account_concurrency_invalid", "Account concurrent turn limit cannot be negative"},
		{v.Agent.TickInterval < time.Millisecond, "settings_tick_interval_invalid", "Heartbeat interval must be at least 1 millisecond"},
		{v.Storage.MaxFileBytes < 1, "settings_max_file_size_invalid", "Maximum file size must be at least 1 byte"},
		{v.Storage.TrashRetention < time.Millisecond, "settings_trash_retention_invalid", "Trash retention must be at least 1 millisecond"},
	} {
		if rule.invalid {
			return apperror.Wrap(ErrInvalid, rule.reason, rule.message, nil)
		}
	}
	return nil
}

func (s *Speech) Normalize() error {
	return s.NormalizeFor("")
}

func (v Voice) ValidFor(provider string) bool {
	if provider == "audiocpp" {
		return !v.Builtin || v.ID != ""
	}
	return !v.Builtin && ValidVoiceID(v.ID)
}

func (s *Speech) NormalizeFor(provider string) error {
	if provider == "audiocpp" {
		if (s.SampleRate == 0) != (s.Channels == 0) || s.Channels > 2 || s.SampleRate > math.MaxInt32 {
			return apperror.Wrap(ErrInvalid, "audio_format_invalid", "Provide the sample rate and mono or stereo channel count together", nil)
		}
	} else {
		s.SampleRate, s.Channels = 0, 0
	}
	for _, rule := range []struct {
		invalid bool
		reason  string
		message string
	}{
		{math.IsNaN(s.CFGScale) || math.IsInf(s.CFGScale, 0) || s.CFGScale < 0, "settings_speech_guidance_invalid", "Speech guidance scale must be a finite nonnegative number"},
		{s.RequestTimeout <= 0, "settings_speech_timeout_invalid", "Speech request timeout must be greater than zero"},
		{s.MaxAudioBytes < 0, "settings_max_audio_size_invalid", "Maximum speech audio size cannot be negative"},
	} {
		if rule.invalid {
			return apperror.Wrap(ErrInvalid, rule.reason, rule.message, nil)
		}
	}
	s.Instruction = strings.TrimSpace(s.Instruction)
	if s.Instruction == "" {
		s.Instruction = defaultSpeechInstruction
	}
	s.DefaultVoice = strings.TrimSpace(s.DefaultVoice)
	if len(s.Voices) == 0 {
		s.Voices = nil
	}
	aliases := make(map[string]struct{}, len(s.Voices))
	for index := range s.Voices {
		voice := &s.Voices[index]
		voice.Alias = strings.TrimSpace(voice.Alias)
		voice.ID = strings.TrimSpace(voice.ID)
		if !ValidVoiceAlias(voice.Alias) || !voice.ValidFor(provider) {
			return apperror.Wrap(ErrInvalid, "settings_voice_invalid", fmt.Sprintf("Voice %d has an invalid alias or ID", index+1), nil)
		}
		if _, exists := aliases[voice.Alias]; exists {
			return apperror.Wrap(ErrInvalid, "settings_voice_duplicate", fmt.Sprintf("Voice alias %q is duplicated", voice.Alias), nil)
		}
		aliases[voice.Alias] = struct{}{}
	}
	if s.DefaultVoice == "" && len(s.Voices) > 0 {
		s.DefaultVoice = s.Voices[0].Alias
	}
	if s.DefaultVoice != "" {
		if _, exists := aliases[s.DefaultVoice]; !exists {
			return apperror.Wrap(ErrInvalid, "settings_default_voice_invalid", "Select a configured voice as the default", nil)
		}
	}
	return nil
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
