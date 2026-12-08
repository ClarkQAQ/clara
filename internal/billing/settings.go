package billing

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"clara/internal/apperror"
)

type Settings struct {
	Tiers         []Tier `json:"tiers"`
	DefaultTierID string `json:"default_tier_id,omitempty"`
}

type Tier struct {
	ID              string        `json:"id"`
	Name            string        `json:"name"`
	DefaultDuration time.Duration `json:"default_duration_ns"`
	NoExpiration    bool          `json:"no_expiration,omitzero"`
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
	ErrInvalid      = apperror.New("billing_invalid", "Invalid billing settings or operation")
	ErrConflict     = apperror.New("billing_operation_conflict", "Billing operation ID is already in use")
	ErrSubscription = apperror.New("subscription_changed", "Subscription changed. Refresh and try again.")
	ErrInsufficient = apperror.New("insufficient_credit", "Insufficient quota and balance")
	ErrCurrency     = apperror.New("billing_currency_mismatch", "Billing currency is missing or does not match the ledger")

	errDefaultTierNotFound = apperror.Wrap(ErrInvalid, "billing_default_tier_not_found", "The default subscription tier does not exist", nil)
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
	}
	ids := make(map[string]bool, len(s.Tiers))
	for i := range s.Tiers {
		tier := &s.Tiers[i]
		tier.Name = strings.TrimSpace(tier.Name)
		validTierDuration := tier.NoExpiration && tier.DefaultDuration == 0 || !tier.NoExpiration && validDuration(tier.DefaultDuration)
		if !stableID.MatchString(tier.ID) || ids[tier.ID] || !validName(tier.Name) || !validTierDuration {
			return apperror.Wrap(ErrInvalid, "billing_tier_invalid", fmt.Sprintf("Tier %d has an invalid ID, name, or duration", i+1), nil)
		}
		ids[tier.ID] = true
		if tier.Unlimited && len(tier.Windows) != 0 || !tier.Unlimited && len(tier.Windows) == 0 {
			return apperror.Wrap(ErrInvalid, "billing_tier_quota_conflict", fmt.Sprintf("Tier %s has inconsistent quota windows and unlimited settings", tier.Name), nil)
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
				return apperror.Wrap(ErrInvalid, "billing_tier_window_invalid", fmt.Sprintf("Tier %s has an invalid quota window at position %d", tier.Name, j+1), nil)
			}
			window.Amount = FormatAmount(amount)
			windowIDs[window.ID] = true
		}
	}
	if s.DefaultTierID != "" && !ids[s.DefaultTierID] {
		return errDefaultTierNotFound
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

func (s Settings) DefaultTier() (Tier, bool) {
	return s.tier(s.DefaultTierID)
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
