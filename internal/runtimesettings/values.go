package runtimesettings

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"clara-cloud/internal/billing"
)

var (
	ErrConflict = errors.New("设置已更新，请重新加载")
	ErrInvalid  = errors.New("设置无效")
)

type Values struct {
	Revision int64            `json:"revision"`
	Account  Account          `json:"account"`
	Agent    Agent            `json:"agent"`
	Storage  Storage          `json:"storage"`
	Speech   Speech           `json:"speech"`
	Billing  billing.Settings `json:"billing"`
}

type Account struct {
	Registration bool          `json:"registration"`
	SessionTTL   time.Duration `json:"session_ttl_ns"`
}

type Agent struct {
	MaxConcurrentTurns   int   `json:"max_concurrent_turns"`
	QuotaConcurrentTurns int   `json:"quota_concurrent_turns"`
	QuotaTokensPerMonth  int64 `json:"quota_tokens_per_month"`
}

type Storage struct {
	MaxFileBytes      int64         `json:"max_file_bytes"`
	QuotaStorageBytes int64         `json:"quota_storage_bytes"`
	TrashRetention    time.Duration `json:"trash_retention_ns"`
}

type Speech struct {
	Voices         []Voice       `json:"voices"`
	DefaultVoice   string        `json:"default_voice"`
	Instruction    string        `json:"instruction"`
	CFGScale       float64       `json:"cfg_scale"`
	Seed           int           `json:"seed"`
	RequestTimeout time.Duration `json:"request_timeout_ns"`
	MaxAudioBytes  int64         `json:"max_audio_bytes"`
}

type Voice struct {
	Alias string `json:"alias"`
	ID    string `json:"id"`
}

const defaultSpeechInstruction = "Speak clearly and naturally."

func Defaults() Values {
	return Values{
		Account: Account{Registration: true, SessionTTL: 30 * 24 * time.Hour},
		Agent: Agent{
			MaxConcurrentTurns:   8,
			QuotaConcurrentTurns: 4,
		},
		Storage: Storage{
			MaxFileBytes:      32 << 20,
			QuotaStorageBytes: 256 << 20,
			TrashRetention:    7 * 24 * time.Hour,
		},
		Speech: Speech{
			Instruction:    defaultSpeechInstruction,
			CFGScale:       1,
			Seed:           42,
			RequestTimeout: 10 * time.Minute,
			MaxAudioBytes:  256 << 20,
		},
	}
}

func (v Values) clone() Values {
	v.Speech.Voices = slices.Clone(v.Speech.Voices)
	v.Billing = v.Billing.Clone()
	return v
}

func (v *Values) normalize() error {
	for _, rule := range []struct {
		invalid bool
		message string
	}{
		{v.Account.SessionTTL < time.Millisecond, "会话有效期必须至少为 1 毫秒"},
		{v.Agent.MaxConcurrentTurns < 1, "全站并行任务数必须至少为 1"},
		{v.Agent.QuotaConcurrentTurns < 0, "单账号并行任务数不能为负数"},
		{v.Agent.QuotaTokensPerMonth < 0, "单账号月度令牌额度不能为负数"},
		{v.Storage.MaxFileBytes < 1, "单文件大小上限必须至少为 1 字节"},
		{v.Storage.QuotaStorageBytes < 0, "单账号存储额度不能为负数"},
		{v.Storage.TrashRetention < time.Millisecond, "回收站保留时长必须至少为 1 毫秒"},
		{math.IsNaN(v.Speech.CFGScale) || math.IsInf(v.Speech.CFGScale, 0) || v.Speech.CFGScale < 0, "语音引导强度必须是非负有限数值"},
		{v.Speech.RequestTimeout <= 0, "语音请求时限必须大于零"},
		{v.Speech.MaxAudioBytes < 0, "语音音频大小上限不能为负数"},
	} {
		if rule.invalid {
			return fmt.Errorf("%w：%s", ErrInvalid, rule.message)
		}
	}
	if err := v.Speech.normalize(); err != nil {
		return err
	}
	if err := v.Billing.Normalize(); err != nil {
		return fmt.Errorf("%w：%w", ErrInvalid, err)
	}
	return nil
}

func (s *Speech) normalize() error {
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
		if !ValidVoiceAlias(voice.Alias) || !ValidVoiceID(voice.ID) {
			return fmt.Errorf("%w：第 %d 个语音别名或 ID 格式无效", ErrInvalid, index+1)
		}
		if _, exists := aliases[voice.Alias]; exists {
			return fmt.Errorf("%w：语音别名 %q 重复", ErrInvalid, voice.Alias)
		}
		aliases[voice.Alias] = struct{}{}
	}
	if s.DefaultVoice == "" && len(s.Voices) > 0 {
		s.DefaultVoice = s.Voices[0].Alias
	}
	if s.DefaultVoice != "" {
		if _, exists := aliases[s.DefaultVoice]; !exists {
			return fmt.Errorf("%w：请选择已配置的默认语音", ErrInvalid)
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
