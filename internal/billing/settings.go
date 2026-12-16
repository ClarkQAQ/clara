package billing

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"clara/internal/apperror"
)

type ToolRight struct {
	ChannelID     string `json:"channel_id,omitempty"`
	LegacyInherit bool   `json:"inherit,omitzero"`
}

type Rights struct {
	Search          ToolRight  `json:"search,omitzero"`
	Speech          ToolRight  `json:"speech,omitzero"`
	Document        ToolRight  `json:"document,omitzero"`
	ASR             *ToolRight `json:"asr,omitzero"`
	PersonalAgent   bool       `json:"personal_agent"`
	StorageDisabled bool       `json:"storage_disabled,omitzero"`
	StorageBytes    int64      `json:"storage_bytes"`
	ModelIDs        []string   `json:"available_model_ids,omitempty"`
	LegacyModelIDs  []string   `json:"model_ids,omitempty"`
}

type Offer struct {
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	Price        string        `json:"price"`
	Duration     time.Duration `json:"duration_ns"`
	Monthly      bool          `json:"monthly,omitzero"`
	NoExpiration bool          `json:"no_expiration,omitzero"`
}

type Plan struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Headline    string `json:"headline,omitempty"`
	Description string `json:"description,omitempty"`
	Term        string `json:"term"`
	Notes       []Note `json:"notes,omitempty"`
	Featured    bool   `json:"featured,omitzero"`
	Published   bool   `json:"published,omitzero"`
	Archived    bool   `json:"archived,omitzero"`
}

type Note struct {
	Text     string `json:"text"`
	LinkText string `json:"link_text,omitempty"`
	URL      string `json:"url,omitempty"`
}

type Benefit struct {
	Icon string `json:"icon"`
	Text string `json:"text"`
}

type Topup struct {
	ID     string `json:"id"`
	Price  string `json:"price"`
	Amount string `json:"amount"`
}

type Settings struct {
	Revision            int64   `json:"-"`
	PaymentVersion      *int64  `json:"payment_revision,omitempty"`
	LegacyBase          *Rights `json:"base,omitzero"`
	LegacyDefaultTierID string  `json:"default_tier_id,omitempty"`
	Topups              []Topup `json:"topups,omitempty"`
	Plans               []Plan  `json:"plans,omitempty"`
	Tiers               []Tier  `json:"tiers"`
	DefaultTierID       string  `json:"fallback_tier_id,omitempty"`
}

type Tier struct {
	PlanID               string        `json:"plan_id,omitempty"`
	Label                string        `json:"label,omitempty"`
	Price                string        `json:"price,omitempty"`
	Benefits             []Benefit     `json:"benefits,omitempty"`
	Monthly              bool          `json:"monthly,omitzero"`
	Description          string        `json:"description,omitempty"`
	Featured             bool          `json:"featured,omitzero"`
	Published            bool          `json:"published,omitzero"`
	Archived             bool          `json:"archived,omitzero"`
	BalanceOnly          bool          `json:"balance_only,omitzero"`
	Offers               []Offer       `json:"offers,omitempty"`
	Rights               Rights        `json:"rights"`
	LegacyInheritStorage bool          `json:"inherit_storage,omitzero"`
	ID                   string        `json:"id"`
	Name                 string        `json:"name"`
	DefaultDuration      time.Duration `json:"default_duration_ns"`
	NoExpiration         bool          `json:"no_expiration,omitzero"`
	Unlimited            bool          `json:"unlimited"`
	Windows              []QuotaWindow `json:"windows"`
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
	errPlanInvalid         = apperror.Wrap(ErrInvalid, "billing_plan_invalid", "Invalid subscription plan, term, or tier assignment", nil)
	errTierLabelInvalid    = apperror.Wrap(ErrInvalid, "billing_tier_label_invalid", "Choose distinct labels for the tiers of a plan", nil)
	errBenefitInvalid      = apperror.Wrap(ErrInvalid, "billing_benefit_invalid", "A benefit requires an icon and text", nil)
	errNoteInvalid         = apperror.Wrap(ErrInvalid, "billing_note_invalid", "Invalid subscription note or link", nil)
)

var (
	stableID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	currency = regexp.MustCompile(`^[A-Z]{3}$`)
)

func (r Rights) clone() Rights {
	r.ModelIDs = slices.Clone(r.ModelIDs)
	r.LegacyModelIDs = slices.Clone(r.LegacyModelIDs)
	if r.ASR != nil {
		r.ASR = new(*r.ASR)
	}
	return r
}

func (s Settings) Clone() Settings {
	if s.PaymentVersion != nil {
		s.PaymentVersion = new(*s.PaymentVersion)
	}
	if s.LegacyBase != nil {
		s.LegacyBase = new(s.LegacyBase.clone())
	}
	s.Plans = slices.Clone(s.Plans)
	for i := range s.Plans {
		s.Plans[i].Notes = slices.Clone(s.Plans[i].Notes)
	}
	s.Topups = slices.Clone(s.Topups)
	s.Tiers = slices.Clone(s.Tiers)
	for i := range s.Tiers {
		s.Tiers[i].Benefits = slices.Clone(s.Tiers[i].Benefits)
		s.Tiers[i].Windows = slices.Clone(s.Tiers[i].Windows)
		s.Tiers[i].Offers = slices.Clone(s.Tiers[i].Offers)
		s.Tiers[i].Rights = s.Tiers[i].Rights.clone()
	}
	return s
}

func (s Settings) PaymentRevision() int64 {
	if s.PaymentVersion != nil {
		return *s.PaymentVersion
	}
	return s.Revision
}

// UpgradeLegacy reports whether a stored catalog needs to be rewritten.
func (s *Settings) UpgradeLegacy() bool {
	// Legacy model IDs granted access to additional models.
	changed := false
	for i := range s.Tiers {
		if s.Tiers[i].Rights.LegacyModelIDs != nil {
			s.Tiers[i].Rights.LegacyModelIDs = nil
			changed = true
		}
	}
	if s.LegacyBase == nil && s.LegacyDefaultTierID == "" {
		return changed
	}
	base := Rights{}
	if s.LegacyBase != nil {
		base = *s.LegacyBase
	}
	for i := range s.Tiers {
		t := &s.Tiers[i]
		r := &t.Rights
		if t.LegacyInheritStorage {
			r.StorageBytes = base.StorageBytes
			t.LegacyInheritStorage = false
		}
		if r.Search.LegacyInherit {
			r.Search = base.Search
		}
		if r.Speech.LegacyInherit {
			r.Speech = base.Speech
		}
		if r.Document.LegacyInherit {
			r.Document = base.Document
		}
		if r.ASR == nil || r.ASR.LegacyInherit {
			r.ASR = nil
			if base.ASR != nil {
				r.ASR = new(*base.ASR)
			}
		}
	}
	// A signup grant never becomes a fallback for existing accounts.
	s.LegacyBase, s.LegacyDefaultTierID = nil, ""
	return true
}

func (r *Rights) normalize() error {
	if r.ASR != nil && *r.ASR == (ToolRight{}) {
		r.ASR = nil
	}
	if r.StorageDisabled {
		r.StorageBytes = 0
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

func (p *Plan) normalize() error {
	p.Name = strings.TrimSpace(p.Name)
	if !stableID.MatchString(p.ID) || !validName(p.Name) || (p.Term != "monthly" && p.Term != "unlimited") {
		return errPlanInvalid
	}
	p.Headline = strings.TrimSpace(p.Headline)
	p.Description = strings.TrimSpace(p.Description)
	if p.Archived {
		p.Published = false
	}
	if len(p.Notes) == 0 {
		p.Notes = nil
	}
	for i := range p.Notes {
		note := &p.Notes[i]
		note.Text = strings.TrimSpace(note.Text)
		note.LinkText = strings.TrimSpace(note.LinkText)
		note.URL = strings.TrimSpace(note.URL)
		if (note.Text == "" && note.LinkText == "") || (note.LinkText == "") != (note.URL == "") {
			return errNoteInvalid
		}
		if note.URL != "" {
			link, err := url.Parse(note.URL)
			if err != nil || link.Hostname() == "" || (link.Scheme != "https" && link.Scheme != "http") {
				return errNoteInvalid
			}
		}
	}
	return nil
}

func (t *Tier) applyPlan(p *Plan) error {
	t.Name = p.Name
	if t.Label != "" {
		t.Name += " " + t.Label
	}
	t.Featured, t.Published, t.Archived = p.Featured, p.Published, p.Archived
	t.Description = p.Description
	t.DefaultDuration = 0
	t.Monthly, t.NoExpiration = p.Term == "monthly", p.Term == "unlimited"
	t.Offers = nil
	t.Price = strings.TrimSpace(t.Price)
	if t.Price != "" {
		t.Offers = []Offer{{ID: t.ID, Name: p.Term, Price: t.Price, Monthly: t.Monthly, NoExpiration: t.NoExpiration}}
	}
	if len(t.Benefits) == 0 {
		t.Benefits = nil
	}
	for i := range t.Benefits {
		benefit := &t.Benefits[i]
		benefit.Icon = strings.TrimSpace(benefit.Icon)
		benefit.Text = strings.TrimSpace(benefit.Text)
		if benefit.Icon == "" || benefit.Text == "" {
			return errBenefitInvalid
		}
	}
	return nil
}

func (s *Settings) normalizePlans() error {
	if len(s.Plans) == 0 {
		s.Plans = nil
		for _, tier := range s.Tiers {
			if tier.PlanID != "" {
				return errPlanInvalid
			}
		}
		return nil
	}
	children := make(map[string][]Tier, len(s.Plans))
	for _, tier := range s.Tiers {
		children[tier.PlanID] = append(children[tier.PlanID], tier)
	}
	tiers := s.Tiers[:0]
	for i := range s.Plans {
		plan := &s.Plans[i]
		if err := plan.normalize(); err != nil {
			return err
		}
		group := children[plan.ID]
		if len(group) == 0 {
			return errPlanInvalid
		}
		delete(children, plan.ID)
		labels := make(map[string]bool, len(group))
		for _, tier := range group {
			tier.Label = strings.TrimSpace(tier.Label)
			if (len(group) > 1 || tier.Label != "") && (!validName(tier.Label) || labels[tier.Label]) {
				return errTierLabelInvalid
			}
			labels[tier.Label] = true
			if err := tier.applyPlan(plan); err != nil {
				return err
			}
			tiers = append(tiers, tier)
		}
	}
	if len(children) > 0 {
		return errPlanInvalid
	}
	s.Tiers = tiers
	return nil
}

func (s *Settings) Normalize() error {
	s.UpgradeLegacy()
	if err := s.normalizePlans(); err != nil {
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
		if !stableID.MatchString(tier.ID) || ids[tier.ID] || (tier.PlanID == "" && !validName(tier.Name)) || !validTerm(tier.DefaultDuration, tier.Monthly, tier.NoExpiration) {
			return apperror.Wrap(ErrInvalid, "billing_tier_invalid", fmt.Sprintf("Tier %d has an invalid ID, name, or duration", i+1), nil)
		}
		ids[tier.ID] = true
		tier.Description = strings.TrimSpace(tier.Description)
		if err := tier.Rights.normalize(); err != nil {
			return err
		}
		if tier.Archived {
			tier.Published = false
		}
		if len(tier.Offers) == 0 {
			tier.Offers = nil
		}
		offerIDs := make(map[string]bool, len(tier.Offers))
		for j := range tier.Offers {
			offer := &tier.Offers[j]
			offer.Name = strings.TrimSpace(offer.Name)
			durationOK := validTerm(offer.Duration, offer.Monthly, offer.NoExpiration)
			if !stableID.MatchString(offer.ID) || offerIDs[offer.ID] || !validName(offer.Name) || !durationOK || !normalizePositive(&offer.Price) {
				return apperror.Wrap(ErrInvalid, "billing_offer_invalid", "Invalid purchase option", nil)
			}
			offerIDs[offer.ID] = true
			if tier.PlanID != "" {
				tier.Price = offer.Price
			}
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

func validTerm(duration time.Duration, monthly, permanent bool) bool {
	if monthly || permanent {
		return monthly != permanent && duration == 0
	}
	return validDuration(duration)
}
