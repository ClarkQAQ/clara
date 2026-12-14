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

type ToolRight struct {
	ChannelID string `json:"channel_id,omitempty"`
	Inherit   bool   `json:"inherit,omitzero"`
}

type Rights struct {
	Search   ToolRight `json:"search,omitzero"`
	Speech   ToolRight `json:"speech,omitzero"`
	Document ToolRight `json:"document,omitzero"`
	// Omitted ASR inherits on a tier. An explicit empty right disables it.
	ASR           *ToolRight `json:"asr,omitzero"`
	PersonalAgent bool       `json:"personal_agent"`
	StorageBytes  int64      `json:"storage_bytes"`
	ModelIDs      []string   `json:"model_ids,omitempty"`
}

type Offer struct {
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	Price        string        `json:"price"`
	Duration     time.Duration `json:"duration_ns"`
	NoExpiration bool          `json:"no_expiration,omitzero"`
}

type Topup struct {
	ID     string `json:"id"`
	Price  string `json:"price"`
	Amount string `json:"amount"`
}

type Settings struct {
	Revision      int64   `json:"-"`
	Base          Rights  `json:"base"`
	Topups        []Topup `json:"topups,omitempty"`
	Tiers         []Tier  `json:"tiers"`
	DefaultTierID string  `json:"default_tier_id,omitempty"`
}

type Tier struct {
	Description     string        `json:"description,omitempty"`
	Featured        bool          `json:"featured,omitzero"`
	Published       bool          `json:"published,omitzero"`
	Archived        bool          `json:"archived,omitzero"`
	BalanceOnly     bool          `json:"balance_only,omitzero"`
	Offers          []Offer       `json:"offers,omitempty"`
	Rights          Rights        `json:"rights"`
	InheritStorage  bool          `json:"inherit_storage,omitzero"`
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
	ErrCatalogChanged = apperror.New("billing_catalog_changed", "The billing catalog has changed. Reload and try again.")
	ErrInvalid        = apperror.New("billing_invalid", "Invalid billing settings or operation")
	ErrConflict       = apperror.New("billing_operation_conflict", "Billing operation ID is already in use")
	ErrSubscription   = apperror.New("subscription_changed", "Subscription changed. Refresh and try again.")
	ErrInsufficient   = apperror.New("insufficient_credit", "Insufficient quota and balance")
	ErrCurrency       = apperror.New("billing_currency_mismatch", "Billing currency is missing or does not match the ledger")

	errDefaultTierNotFound = apperror.Wrap(ErrInvalid, "billing_default_tier_not_found", "The default subscription tier does not exist", nil)
)

var (
	stableID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	currency = regexp.MustCompile(`^[A-Z]{3}$`)
)

func (r Rights) clone() Rights {
	r.ModelIDs = slices.Clone(r.ModelIDs)
	if r.ASR != nil {
		r.ASR = new(*r.ASR)
	}
	return r
}

func (s Settings) Clone() Settings {
	s.Base = s.Base.clone()
	s.Topups = slices.Clone(s.Topups)
	s.Tiers = slices.Clone(s.Tiers)
	for i := range s.Tiers {
		s.Tiers[i].Windows = slices.Clone(s.Tiers[i].Windows)
		s.Tiers[i].Offers = slices.Clone(s.Tiers[i].Offers)
		s.Tiers[i].Rights = s.Tiers[i].Rights.clone()
	}
	return s
}

func (r *Rights) normalize(base bool) error {
	if base && r.ASR != nil && *r.ASR == (ToolRight{}) {
		r.ASR = nil
	}
	if !base && r.ASR == nil {
		r.ASR = &ToolRight{Inherit: true}
	}
	if r.StorageBytes < 0 {
		return apperror.Wrap(ErrInvalid, "settings_storage_quota_invalid", "Account storage quota cannot be negative", nil)
	}
	if len(r.ModelIDs) == 0 {
		r.ModelIDs = nil
	}
	seen := make(map[string]bool, len(r.ModelIDs))
	for _, id := range r.ModelIDs {
		if strings.TrimSpace(id) == "" || seen[id] {
			return apperror.Wrap(ErrInvalid, "billing_model_invalid", "Choose distinct model IDs", nil)
		}
		seen[id] = true
	}
	return nil
}

func normalizePositive(raw *string) bool {
	value, err := ParseAmount(strings.TrimSpace(*raw))
	if err != nil || value.Sign() <= 0 {
		return false
	}
	*raw = FormatAmount(value)
	return true
}

func (s *Settings) Normalize() error {
	if err := s.Base.normalize(true); err != nil {
		return err
	}
	topupIDs := make(map[string]bool, len(s.Topups))
	if len(s.Topups) == 0 {
		s.Topups = nil
	}
	for i := range s.Topups {
		t := &s.Topups[i]
		if !stableID.MatchString(t.ID) || topupIDs[t.ID] || !normalizePositive(&t.Amount) || !normalizePositive(&t.Price) {
			return apperror.Wrap(ErrInvalid, "billing_topup_invalid", "Invalid top-up ID, amount, or price", nil)
		}
		topupIDs[t.ID] = true
	}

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
		tier.Description = strings.TrimSpace(tier.Description)
		if err := tier.Rights.normalize(false); err != nil {
			return err
		}
		if tier.Archived {
			tier.Published = false
		}
		if len(tier.Offers) == 0 {
			tier.Offers = nil
			if tier.Published {
				return apperror.Wrap(ErrInvalid, "billing_offer_required", "A published tier requires a purchase option", nil)
			}
		}
		offerIDs := make(map[string]bool, len(tier.Offers))
		for j := range tier.Offers {
			offer := &tier.Offers[j]
			offer.Name = strings.TrimSpace(offer.Name)
			durationOK := offer.NoExpiration && offer.Duration == 0 || !offer.NoExpiration && validDuration(offer.Duration)
			if !stableID.MatchString(offer.ID) || offerIDs[offer.ID] || !validName(offer.Name) || !durationOK || !normalizePositive(&offer.Price) {
				return apperror.Wrap(ErrInvalid, "billing_offer_invalid", "Invalid purchase option", nil)
			}
			offerIDs[offer.ID] = true
		}
		if tier.Unlimited && tier.BalanceOnly || (tier.Unlimited || tier.BalanceOnly) != (len(tier.Windows) == 0) {
			return apperror.Wrap(ErrInvalid, "billing_tier_quota_conflict", fmt.Sprintf("Tier %s has inconsistent quota windows and unlimited settings", tier.Name), nil)
		}
		if len(tier.Windows) == 0 {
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
	if tier, ok := s.DefaultTier(); s.DefaultTierID != "" && (!ok || tier.Archived) {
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
