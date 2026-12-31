package requestlog

import (
	"encoding/json"
	"slices"
	"time"
)

type Entry struct {
	Sequence        int64           `json:"sequence"`
	Account         string          `json:"account"`
	AccountName     string          `json:"account_name,omitempty"`
	Kind            string          `json:"kind"`
	InboundProtocol string          `json:"inbound_protocol,omitempty"`
	Upstream        *Upstream       `json:"upstream,omitempty"`
	TPS             *float64        `json:"tps,omitempty"`
	Alias           string          `json:"model"`
	Protocol        string          `json:"protocol"`
	State           string          `json:"state"`
	Status          int             `json:"status"`
	Started         int64           `json:"started_at"`
	Finished        int64           `json:"finished_at,omitempty"`
	RetryStartedAt  int64           `json:"retry_started_at,omitempty"`
	PriorFailedMs   int64           `json:"prior_failed_ms,omitempty"`
	Attempts        json.RawMessage `json:"attempts"`
	Usage           json.RawMessage `json:"usage,omitempty"`
	PriceVersion    int64           `json:"price_version,omitempty"`
	Price           json.RawMessage `json:"price,omitempty"`
	PriceName       string          `json:"price_name,omitempty"`
	BillingCurrency string          `json:"billing_currency,omitempty"`
	Amount          *string         `json:"amount,omitempty"`
	BalanceAmount   *string         `json:"balance_amount,omitempty"`
}

type Upstream struct {
	Channel     string `json:"channel"`
	ChannelName string `json:"channel_name,omitempty"`
	KeyID       string `json:"key_id,omitempty"`
	KeyName     string `json:"key_name,omitempty"`
	Model       string `json:"model"`
	Protocol    string `json:"protocol"`
}
type AttemptError struct {
	At         int64  `json:"at"`
	DurationMs int64  `json:"duration_ms"`
	Status     int    `json:"status,omitempty"`
	Code       string `json:"code"`
	Message    string `json:"message,omitempty"`
}
type Attempt struct {
	Channel       string         `json:"channel"`
	KeyID         string         `json:"key_id,omitempty"`
	Model         string         `json:"model"`
	Protocol      string         `json:"protocol"`
	Status        int            `json:"status,omitempty"`
	Result        string         `json:"result"`
	ChannelName   string         `json:"channel_name,omitempty"`
	KeyName       string         `json:"key_name,omitempty"`
	DurationMs    int64          `json:"duration_ms"`
	FirstOutputAt *int64         `json:"first_output_at,omitempty"`
	OutputMs      *int64         `json:"output_ms,omitempty"`
	Errors        []AttemptError `json:"errors,omitempty"`
}

type Usage struct {
	Unit     string `json:"unit,omitempty"`
	Quantity *int64 `json:"quantity,omitempty"`
	Input    *int64 `json:"input_tokens,omitempty"`
	Cached   *int64 `json:"cached_tokens,omitempty"`
	Output   *int64 `json:"output_tokens,omitempty"`
	Total    *int64 `json:"total_tokens,omitempty"`
}

// LoggedUsage decodes account-visible token and tool counters. The cache
// rate is a fraction and is omitted when the provider did not report it.
func LoggedUsage(raw json.RawMessage) (input, output *int64, cacheHitRate *float64, quantity *int64) {
	var usage Usage
	if len(raw) == 0 || json.Unmarshal(raw, &usage) != nil {
		return nil, nil, nil, nil
	}
	if usage.Input != nil && usage.Cached != nil && *usage.Input > 0 && *usage.Cached >= 0 && *usage.Cached <= *usage.Input {
		rate := float64(*usage.Cached) / float64(*usage.Input)
		cacheHitRate = &rate
	}
	return usage.Input, usage.Output, cacheHitRate, usage.Quantity
}

type Filter struct {
	OmitStatistics              bool
	HistoryOnly                 bool
	CalendarFrom, CalendarUntil time.Time
	From, Until                 int64
	Account, Model, State, Kind string
	Source                      string
}

var apiProtocols = []string{"responses", "completions", "responses.websocket"}

func SourceOfProtocol(protocol string) string {
	if protocol == "agent" || protocol == "tool" {
		return protocol
	}
	if slices.Contains(apiProtocols, protocol) {
		return "api"
	}
	return "other"
}

type Snapshot struct {
	Running, Entries              []Entry
	Cursor, Next                  int64
	Count, Succeeded, Tokens, P95 int64
	Hours                         []Hour
	Days                          []Day
}

type Hour struct{ Start, Count, Tokens int64 }

type Update struct {
	Cursor int64
	Entry  *Entry
	Reset  bool
}
