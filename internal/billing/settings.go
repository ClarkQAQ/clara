package billing

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type Settings struct {
	Tiers []Tier `json:"tiers"`
}

type Tier struct {
	ID              string        `json:"id"`
	Name            string        `json:"name"`
	DefaultDuration time.Duration `json:"default_duration_ns"`
	Unlimited       bool          `json:"unlimited"`
	Windows         []QuotaWindow `json:"windows"`
}

type QuotaWindow struct {
	ID     string        `json:"id"`
	Name   string        `json:"name"`
	Period time.Duration `json:"period_ns"`
	Amount string        `json:"amount"`
}

var (
	ErrInvalid      = errors.New("计费设置或操作无效")
	ErrConflict     = errors.New("计费操作标识已使用")
	ErrSubscription = errors.New("订阅状态已变化，请刷新后重试")
	ErrInsufficient = errors.New("可用额度和余额不足")
	ErrCurrency     = errors.New("计费币种未配置或与账本币种不一致")
)

var (
	stableID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	currency = regexp.MustCompile(`^[A-Z]{3}$`)
)

func (s Settings) Clone() Settings {
	s.Tiers = slices.Clone(s.Tiers)
	for i := range s.Tiers {
		s.Tiers[i].Windows = slices.Clone(s.Tiers[i].Windows)
	}
	return s
}

func (s *Settings) Normalize() error {
	if len(s.Tiers) == 0 {
		s.Tiers = nil
		return nil
	}
	ids := make(map[string]bool, len(s.Tiers))
	for i := range s.Tiers {
		tier := &s.Tiers[i]
		tier.Name = strings.TrimSpace(tier.Name)
		if !stableID.MatchString(tier.ID) || ids[tier.ID] || !validName(tier.Name) || !validDuration(tier.DefaultDuration) {
			return fmt.Errorf("%w：第 %d 个订阅档位的标识、名称或有效期无效", ErrInvalid, i+1)
		}
		ids[tier.ID] = true
		if tier.Unlimited && len(tier.Windows) != 0 || !tier.Unlimited && len(tier.Windows) == 0 {
			return fmt.Errorf("%w：档位 %s 的额度窗口与不限额设置不一致", ErrInvalid, tier.Name)
		}
		if tier.Unlimited {
			tier.Windows = nil
		}
		windowIDs := make(map[string]bool, len(tier.Windows))
		for j := range tier.Windows {
			window := &tier.Windows[j]
			window.Name = strings.TrimSpace(window.Name)
			amount, err := ParseAmount(window.Amount)
			if !stableID.MatchString(window.ID) || windowIDs[window.ID] || !validName(window.Name) || !validDuration(window.Period) || err != nil || amount.Sign() < 0 {
				return fmt.Errorf("%w：档位 %s 的第 %d 个额度窗口无效", ErrInvalid, tier.Name, j+1)
			}
			window.Amount = FormatAmount(amount)
			windowIDs[window.ID] = true
		}
	}
	return nil
}

func DecodeSettings(raw json.RawMessage) (Settings, error) {
	var s Settings
	if len(raw) != 0 {
		if err := json.Unmarshal(raw, &s); err != nil {
			return Settings{}, fmt.Errorf("decode billing settings: %w", err)
		}
	}
	if err := s.Normalize(); err != nil {
		return Settings{}, err
	}
	return s, nil
}

func (s Settings) tier(id string) (Tier, bool) {
	for _, tier := range s.Tiers {
		if tier.ID == id {
			return tier, true
		}
	}
	return Tier{}, false
}

func validName(name string) bool {
	return name != "" && utf8.RuneCountInString(name) <= 80 && strings.IndexFunc(name, unicode.IsControl) < 0
}

func validDuration(value time.Duration) bool {
	return value >= time.Millisecond && value%time.Millisecond == 0
}
