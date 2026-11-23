package relay

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"clara-cloud/internal/apperror"
	"clara-cloud/internal/billing"
	"clara-cloud/internal/requestlog"
)

const (
	defaultPricingTimezone = "Asia/Shanghai"
	minutesPerDay          = 24 * 60
	minutesPerWeek         = 7 * minutesPerDay
	priceTimeFormat        = "15:04"
	priceNameMaxLength     = 80
)

type WeeklyPriceSchedule struct {
	Timezone string            `json:"timezone"`
	Rules    []WeeklyPriceRule `json:"rules"`
}

type WeeklyPriceRule struct {
	Name      string  `json:"name,omitempty"`
	Weekdays  []int32 `json:"weekdays"`
	AllDay    bool    `json:"all_day,omitempty"`
	StartTime string  `json:"start_time,omitempty"`
	EndTime   string  `json:"end_time,omitempty"`
	Input     string  `json:"input"`
	CacheRead string  `json:"cache_read,omitempty"`
	Output    string  `json:"output"`
}

func validPrice(input, cacheRead, output string) bool {
	return billing.ValidTokenPrice(input) && billing.ValidTokenPrice(output) &&
		(cacheRead == "" || billing.ValidTokenPrice(cacheRead))
}

func priceName(name, fallback string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return fallback
	}
	return name
}

func validPriceName(name string) bool {
	return utf8.ValidString(name) && utf8.RuneCountInString(name) <= priceNameMaxLength && strings.IndexFunc(name, unicode.IsControl) < 0
}

func (p Price) DisplayName() string {
	return priceName(p.Name, "Default price")
}

func (r WeeklyPriceRule) DisplayName(index int) string {
	return priceName(r.Name, fmt.Sprintf("Window %d", index+1))
}

func (p Price) positive() bool {
	const positiveDigits = "123456789"
	return strings.ContainsAny(p.Input, positiveDigits) || strings.ContainsAny(p.CacheRead, positiveDigits) || strings.ContainsAny(p.Output, positiveDigits)
}

func (p Price) amount(usage *requestlog.Usage) *string {
	if !p.positive() {
		amount := "0"
		return &amount
	}
	if usage == nil || usage.Input == nil || usage.Output == nil {
		return nil
	}
	var cached int64
	if usage.Cached != nil {
		cached = *usage.Cached
	}
	amount, err := billing.RequestAmount(*usage.Input, cached, *usage.Output, p.Input, p.CacheRead, p.Output)
	if err != nil {
		return nil
	}
	return &amount
}

func normalizeWeeklyPriceSchedule(schedule *WeeklyPriceSchedule) (*WeeklyPriceSchedule, error) {
	if schedule == nil || len(schedule.Rules) == 0 {
		return nil, nil
	}
	timezone := strings.TrimSpace(schedule.Timezone)
	if timezone == "" {
		timezone = defaultPricingTimezone
	}
	if _, err := time.LoadLocation(timezone); err != nil || timezone == "Local" || timezone == "localtime" || timezone == "posixrules" ||
		strings.HasPrefix(timezone, "posix/") || strings.HasPrefix(timezone, "right/") {
		return nil, apperror.Wrap(ErrPrice, "model_pricing_timezone_invalid", "Recurring prices require a valid IANA time zone", nil)
	}

	normalized := &WeeklyPriceSchedule{Timezone: timezone, Rules: slices.Clone(schedule.Rules)}
	var occupied [minutesPerWeek]int
	for i, rule := range normalized.Rules {
		index := i + 1
		rule.Name = strings.TrimSpace(rule.Name)
		if !validPriceName(rule.Name) {
			return nil, apperror.Wrap(ErrPrice, "model_pricing_window_invalid", fmt.Sprintf("Recurring rule %d has an invalid window name", index), nil)
		}
		if !validPrice(rule.Input, rule.CacheRead, rule.Output) {
			return nil, apperror.Wrap(ErrPrice, "model_pricing_rule_price_invalid", fmt.Sprintf("Recurring rule %d has an invalid unit price", index), nil)
		}
		start, duration := rule.window()
		if duration == 0 {
			return nil, apperror.Wrap(ErrPrice, "model_pricing_times_invalid", fmt.Sprintf("Recurring rule %d requires valid and distinct start and end times", index), nil)
		}
		if len(rule.Weekdays) == 0 {
			return nil, apperror.Wrap(ErrPrice, "model_pricing_days_required", fmt.Sprintf("Recurring rule %d requires at least one weekday", index), nil)
		}
		rule.Weekdays = slices.Clone(rule.Weekdays)
		slices.Sort(rule.Weekdays)
		for j, weekday := range rule.Weekdays {
			if weekday < 1 || weekday > 7 || (j > 0 && weekday == rule.Weekdays[j-1]) {
				return nil, apperror.Wrap(ErrPrice, "model_pricing_weekday_invalid", fmt.Sprintf("Recurring rule %d contains an invalid weekday", index), nil)
			}
			first := int(weekday-1)*minutesPerDay + start
			for offset := range duration {
				minute := (first + offset) % minutesPerWeek
				if previous := occupied[minute]; previous != 0 {
					return nil, apperror.Wrap(ErrPrice, "model_pricing_overlap", fmt.Sprintf("Recurring rule %d overlaps rule %d", previous, index), nil)
				}
				occupied[minute] = index
			}
		}
		if rule.AllDay {
			rule.StartTime, rule.EndTime = "", ""
		}
		normalized.Rules[i] = rule
	}
	return normalized, nil
}

func (rule WeeklyPriceRule) window() (start, duration int) {
	if rule.AllDay {
		return 0, minutesPerDay
	}
	from, fromErr := time.Parse(priceTimeFormat, rule.StartTime)
	until, untilErr := time.Parse(priceTimeFormat, rule.EndTime)
	if fromErr != nil || untilErr != nil || from.Format(priceTimeFormat) != rule.StartTime || until.Format(priceTimeFormat) != rule.EndTime {
		return 0, 0
	}
	start = from.Hour()*60 + from.Minute()
	end := until.Hour()*60 + until.Minute()
	return start, (end - start + minutesPerDay) % minutesPerDay
}

func (p Price) effectiveAt(at time.Time) Price {
	schedule := p.WeeklySchedule
	p.WeeklySchedule = nil
	p.Name = p.DisplayName()
	if schedule == nil {
		return p
	}
	location, err := time.LoadLocation(schedule.Timezone)
	if err != nil {
		return p
	}
	local := at.In(location)
	weekday := (int(local.Weekday()) + 6) % 7
	minute := weekday*minutesPerDay + local.Hour()*60 + local.Minute()
	for index, rule := range schedule.Rules {
		start, duration := rule.window()
		for _, day := range rule.Weekdays {
			first := int(day-1)*minutesPerDay + start
			offset := (minute - first + minutesPerWeek) % minutesPerWeek
			if offset < duration {
				p.Name = rule.DisplayName(index)
				p.Input, p.CacheRead, p.Output = rule.Input, rule.CacheRead, rule.Output
				return p
			}
		}
	}
	return p
}
