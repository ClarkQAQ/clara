package runtimesettings

import (
	"cmp"
	"math"
	"reflect"
	"strings"
	"time"

	"clara/internal/apperror"
	"clara/internal/selected/media/cloud"
	store "clara/internal/store/cloud"
	"clara/pkg/util/httputil"
)

type uploadDuration = time.Duration

// UploadIdleDefault returns the module default, or zero for HTTP inheritance.
func UploadIdleDefault() time.Duration { return uploadIdleDefault }

// Keep overrides comparable so snapshots and transactions stay isolated.
// Token counts distinguish an explicit zero from an inherited value.
type Limits struct {
	HTTPTimeout            time.Duration `json:"http_timeout,omitzero"`
	UploadIdleTimeout      time.Duration `json:"upload_idle_timeout,omitzero"`
	ModelRequestBytes      int           `json:"model_request_bytes,omitzero"`
	PersistTimeout         time.Duration `json:"persist_timeout,omitzero"`
	SQLiteBusyTimeout      time.Duration `json:"sqlite_busy_timeout,omitzero"`
	ResponsesSocketTimeout time.Duration `json:"responses_socket_timeout,omitzero"`
	ChannelReceiptTimeout  time.Duration `json:"channel_receipt_timeout,omitzero"`
	WeChatPollTimeout      time.Duration `json:"wechat_poll_timeout,omitzero"`
	IMAPIdleTimeout        time.Duration `json:"imap_idle_timeout,omitzero"`
	IMAPDialTimeout        time.Duration `json:"imap_dial_timeout,omitzero"`
	SMTPTimeout            time.Duration `json:"smtp_timeout,omitzero"`
	PasskeyTimeout         time.Duration `json:"passkey_timeout,omitzero"`
	WebSignerTimeout       time.Duration `json:"web_signer_timeout,omitzero"`
	WebSignerAuthTimeout   time.Duration `json:"web_signer_auth_timeout,omitzero"`

	PDFBytes         int64         `json:"pdf_bytes,omitzero"`
	ImageBytes       int64         `json:"image_bytes,omitzero"`
	OfficeBytes      int64         `json:"office_bytes,omitzero"`
	TextBytes        int64         `json:"text_bytes,omitzero"`
	AudioBytes       int64         `json:"audio_bytes,omitzero"`
	VideoBytes       int64         `json:"video_bytes,omitzero"`
	ZipBytes         int64         `json:"zip_bytes,omitzero"`
	TreeBytes        int           `json:"tree_bytes,omitzero"`
	TreeEntries      int           `json:"tree_entries,omitzero"`
	MessageBytes     int           `json:"message_bytes,omitzero"`
	AnswerBytes      int           `json:"answer_bytes,omitzero"`
	QuoteChars       int           `json:"quote_chars,omitzero"`
	HistoryBytes     int           `json:"history_bytes,omitzero"`
	ReserveTokens    tokenLimit    `json:"reserve_tokens,omitzero"`
	BackgroundTokens tokenLimit    `json:"background_tokens,omitzero"`
	KeepRecentTokens tokenLimit    `json:"keep_recent_tokens,omitzero"`
	SearchBytes      int           `json:"search_bytes,omitzero"`
	ToolTimeout      time.Duration `json:"tool_timeout,omitzero"`
	TaskConcurrency  int           `json:"task_concurrency,omitzero"`
	ParallelTools    int           `json:"parallel_tools,omitzero"`
	OutputBytes      int           `json:"output_bytes,omitzero"`
	ImagePixels      int           `json:"image_pixels,omitzero"`
	MailBytes        int           `json:"mail_bytes,omitzero"`
	InboxBytes       int           `json:"inbox_bytes,omitzero"`
	TickTimeout      time.Duration `json:"tick_timeout,omitzero"`
	TickRetention    time.Duration `json:"tick_retention,omitzero"`
	TemporaryTTL     time.Duration `json:"temporary_ttl,omitzero"`
}

const defaultModelWait = 10 * time.Minute

type ChannelLimits struct {
	UpstreamHeaderTimeout time.Duration `json:"upstream_header_timeout,omitzero"`
	UpstreamIdleTimeout   time.Duration `json:"upstream_idle_timeout,omitzero"`
}

func (l Limits) ChannelDefaults() ChannelLimits {
	return ChannelLimits{UpstreamHeaderTimeout: defaultModelWait, UpstreamIdleTimeout: defaultModelWait}
}

func (c ChannelLimits) Entries() map[string]int64             { return entries(c) }
func (c *ChannelLimits) Apply(changes map[string]int64) error { return applyLimits(c, changes) }

func (c ChannelLimits) Resolve(system Limits, model ModelLimits) ChannelLimits {
	wait := cmp.Or(model.UpstreamHeaderTimeout, c.UpstreamHeaderTimeout, defaultModelWait)
	idle := model.UpstreamIdleTimeout
	if idle == 0 && model.UpstreamHeaderTimeout == 0 {
		idle = c.UpstreamIdleTimeout
	}
	return ChannelLimits{
		UpstreamHeaderTimeout: wait, UpstreamIdleTimeout: cmp.Or(idle, wait),
	}
}

type ToolLimits struct {
	WebTimeout    time.Duration `json:"web_timeout,omitzero"`
	ASRTimeout    time.Duration `json:"asr_timeout,omitzero"`
	SpeechTimeout time.Duration `json:"speech_timeout,omitzero"`
	ImageTimeout  time.Duration `json:"image_timeout,omitzero"`
	MCPTimeout    time.Duration `json:"mcp_timeout,omitzero"`

	WebQueryRunes int           `json:"web_query_runes,omitzero"`
	WebResults    int           `json:"web_results,omitzero"`
	OCRPages      int           `json:"ocr_pages,omitzero"`
	OCRTimeout    time.Duration `json:"ocr_timeout,omitzero"`
	SpeechBytes   int           `json:"speech_bytes,omitzero"`
	ASRBytes      int           `json:"asr_bytes,omitzero"`
	ASRSeconds    int           `json:"asr_seconds,omitzero"`
}

func (l Limits) ToolDefaults() ToolLimits {
	return ToolLimits{}.Effective(l)
}

func (l ToolLimits) Effective(limits ...Limits) ToolLimits {
	var system Limits
	if len(limits) > 0 {
		system = limits[0]
	} else {
		system = DefaultLimits()
	}
	return ToolLimits{
		WebTimeout:    cmp.Or(l.WebTimeout, system.ToolTimeout),
		OCRTimeout:    cmp.Or(l.OCRTimeout, system.ToolTimeout),
		ASRTimeout:    cmp.Or(l.ASRTimeout, system.ToolTimeout),
		SpeechTimeout: cmp.Or(l.SpeechTimeout, system.ToolTimeout),
		ImageTimeout:  cmp.Or(l.ImageTimeout, system.ToolTimeout),
		MCPTimeout:    cmp.Or(l.MCPTimeout, system.ToolTimeout),

		WebQueryRunes: cmp.Or(l.WebQueryRunes, 1024),
		WebResults:    cmp.Or(l.WebResults, 50),
		OCRPages:      cmp.Or(l.OCRPages, mediaconfig.OCRPages),

		SpeechBytes: cmp.Or(l.SpeechBytes, mediaconfig.SpeechBytes),
		ASRBytes:    cmp.Or(l.ASRBytes, mediaconfig.ASRBytes),
		ASRSeconds:  cmp.Or(l.ASRSeconds, mediaconfig.ASRSeconds),
	}
}

func (l ToolLimits) Entries() map[string]int64             { return entries(l) }
func (l *ToolLimits) Apply(changes map[string]int64) error { return applyLimits(l, changes) }

type ModelLimits struct {
	UpstreamHeaderTimeout time.Duration `json:"upstream_header_timeout,omitzero"`
	UpstreamIdleTimeout   time.Duration `json:"upstream_idle_timeout,omitzero"`
	ReserveTokens         tokenLimit    `json:"reserve_tokens,omitzero"`
	BackgroundTokens      tokenLimit    `json:"background_tokens,omitzero"`
	KeepRecentTokens      tokenLimit    `json:"keep_recent_tokens,omitzero"`
	InputImages           int           `json:"input_images,omitzero"`
	ImageOutputPixels     int           `json:"image_output_pixels,omitzero"`
	ImageEdge             int           `json:"image_edge,omitzero"`
}

func (l Limits) ModelDefaults() ModelLimits {
	return ModelLimits{
		UpstreamHeaderTimeout: defaultModelWait,
		UpstreamIdleTimeout:   defaultModelWait,
		ReserveTokens:         l.ReserveTokens,
		BackgroundTokens:      l.BackgroundTokens,
		KeepRecentTokens:      l.KeepRecentTokens,
	}.Effective()
}

func (l ModelLimits) Effective() ModelLimits {
	l.InputImages = cmp.Or(l.InputImages, 32)
	l.ImageOutputPixels = cmp.Or(l.ImageOutputPixels, 4000000)
	l.ImageEdge = cmp.Or(l.ImageEdge, 3072)
	return l
}

func (l ModelLimits) Entries() map[string]int64             { return entries(l) }
func (l *ModelLimits) Apply(changes map[string]int64) error { return applyLimits(l, changes) }

func (l ToolLimits) ForKind(kind string) ToolLimits {
	switch kind {
	case "image":
		return ToolLimits{ImageTimeout: l.ImageTimeout}
	case "mcp":
		return ToolLimits{MCPTimeout: l.MCPTimeout}
	case "search":
		return ToolLimits{WebTimeout: l.WebTimeout, WebQueryRunes: l.WebQueryRunes, WebResults: l.WebResults}
	case "document":
		return ToolLimits{OCRPages: l.OCRPages, OCRTimeout: l.OCRTimeout}
	case "speech":
		return ToolLimits{SpeechTimeout: l.SpeechTimeout, SpeechBytes: l.SpeechBytes}
	case "asr":
		return ToolLimits{ASRTimeout: l.ASRTimeout, ASRBytes: l.ASRBytes, ASRSeconds: l.ASRSeconds}
	}
	return ToolLimits{}
}

func DefaultLimits() Limits { return Defaults().Limits() }

func (s *Store) Limits() Limits {
	if s == nil {
		return DefaultLimits()
	}
	return s.values.Load().Limits()
}

func (v Values) Limits() Limits {
	l := v.Overrides
	policy := l.Compaction(ModelLimits{})
	httpTimeout := cmp.Or(l.HTTPTimeout, httputil.DefaultTimeout)
	tool := cmp.Or(l.ToolTimeout, 10*time.Minute)

	return Limits{
		UploadIdleTimeout: cmp.Or(l.UploadIdleTimeout, UploadIdleDefault(), httpTimeout),
		HTTPTimeout:       httpTimeout, ModelRequestBytes: cmp.Or(l.ModelRequestBytes, 32<<20),
		PersistTimeout:         cmp.Or(l.PersistTimeout, 5*time.Second),
		SQLiteBusyTimeout:      cmp.Or(l.SQLiteBusyTimeout, store.DefaultSQLiteBusyTimeout),
		ResponsesSocketTimeout: cmp.Or(l.ResponsesSocketTimeout, time.Hour),
		ChannelReceiptTimeout:  cmp.Or(l.ChannelReceiptTimeout, 5*time.Second),
		WeChatPollTimeout:      cmp.Or(l.WeChatPollTimeout, 45*time.Second),
		IMAPIdleTimeout:        cmp.Or(l.IMAPIdleTimeout, 20*time.Second),
		IMAPDialTimeout:        cmp.Or(l.IMAPDialTimeout, 5*time.Second),
		SMTPTimeout:            cmp.Or(l.SMTPTimeout, 10*time.Second),
		PasskeyTimeout:         cmp.Or(l.PasskeyTimeout, 2*time.Minute),
		WebSignerTimeout:       cmp.Or(l.WebSignerTimeout, 25*time.Second),
		WebSignerAuthTimeout:   cmp.Or(l.WebSignerAuthTimeout, 45*time.Second),
		PDFBytes:               cmp.Or(l.PDFBytes, v.Storage.MaxFileBytes),
		ImageBytes:             cmp.Or(l.ImageBytes, v.Storage.MaxFileBytes),
		OfficeBytes:            cmp.Or(l.OfficeBytes, v.Storage.MaxFileBytes),
		TextBytes:              cmp.Or(l.TextBytes, v.Storage.MaxFileBytes),
		AudioBytes:             cmp.Or(l.AudioBytes, v.Storage.MaxFileBytes),
		VideoBytes:             cmp.Or(l.VideoBytes, v.Storage.MaxFileBytes),
		ZipBytes:               l.ZipBytes,
		TreeBytes:              l.TreeBytes,
		TreeEntries:            l.TreeEntries,
		MessageBytes:           cmp.Or(l.MessageBytes, 512<<10),
		AnswerBytes:            cmp.Or(l.AnswerBytes, 32<<10),
		QuoteChars:             cmp.Or(l.QuoteChars, 8192),
		HistoryBytes:           cmp.Or(l.HistoryBytes, 4<<20),
		ReserveTokens:          tokens(policy.ReserveTokens),
		BackgroundTokens:       tokens(policy.BackgroundTokens),
		KeepRecentTokens:       tokens(policy.KeepRecentTokens),
		SearchBytes:            cmp.Or(l.SearchBytes, 8192),
		ToolTimeout:            tool,
		TaskConcurrency:        cmp.Or(l.TaskConcurrency, 500),
		ParallelTools:          cmp.Or(l.ParallelTools, 5),
		OutputBytes:            cmp.Or(l.OutputBytes, 512<<10),
		ImagePixels:            cmp.Or(l.ImagePixels, 32000000),
		MailBytes:              cmp.Or(l.MailBytes, 1<<20),
		InboxBytes:             cmp.Or(l.InboxBytes, 512<<10),
		TickTimeout:            cmp.Or(l.TickTimeout, 30*time.Minute),
		TickRetention:          cmp.Or(l.TickRetention, 7*24*time.Hour),
		TemporaryTTL:           cmp.Or(l.TemporaryTTL, 24*time.Hour),
	}
}

// RPCs use the same stable keys as the stored JSON. Only the settings editor
// needs this conversion. Tools consume typed values directly.
func (l Limits) Entries() map[string]int64 { return entries(l) }

type limitSet interface {
	Limits | ToolLimits | ModelLimits | ChannelLimits
}

func entries[T limitSet](l T) map[string]int64 {
	fields := reflect.ValueOf(l)
	values := make(map[string]int64, fields.NumField())
	for i := range fields.NumField() {
		field := fields.Field(i)
		if field.IsZero() {
			continue
		}
		key, _, _ := strings.Cut(fields.Type().Field(i).Tag.Get("json"), ",")
		if n, ok := field.Interface().(tokenLimit); ok {
			values[key] = n.value
		} else {
			values[key] = field.Int()
		}
	}
	return values
}

func (l *Limits) Apply(changes map[string]int64) error {
	return applyLimits(l, changes)
}

func applyLimits[T limitSet](l *T, changes map[string]int64) error {
	next := *l
	fields := reflect.ValueOf(&next).Elem()
	remaining := len(changes)
	for i := range fields.NumField() {
		key, _, _ := strings.Cut(fields.Type().Field(i).Tag.Get("json"), ",")
		value, ok := changes[key]
		if !ok {
			continue
		}
		if count, ok := fields.Field(i).Addr().Interface().(*tokenLimit); ok && value >= -1 {
			if value == -1 {
				*count = tokenLimit{}
			} else {
				*count = tokens(value)
			}
			remaining--
			continue
		}
		expiresInMS := key == "tick_retention" || key == "temporary_ttl"
		maxMS := maxMilliseconds(key)
		invalidMillis := maxMS > 0 && (value%int64(time.Millisecond) != 0 || value > maxMS*int64(time.Millisecond))
		if value < 0 || fields.Field(i).OverflowInt(value) || invalidMillis || expiresInMS && value > 0 && value < int64(time.Millisecond) {
			return apperror.Wrap(ErrInvalid, "settings_limit_invalid", "Invalid limit", map[string]string{"field": key})
		}
		fields.Field(i).SetInt(value)
		remaining--
	}
	if remaining != 0 {
		return apperror.Wrap(ErrInvalid, "settings_limit_unknown", "Unrecognized limit", nil)
	}
	*l = next
	return nil
}

func maxMilliseconds(key string) int64 {
	switch {
	case key == "passkey_timeout":
		return math.MaxUint32 // WebAuthn PublicKeyCredential options.
	case key == "sqlite_busy_timeout", key == "web_signer_timeout", key == "web_signer_auth_timeout", key == "http_timeout":
		return math.MaxInt32 // SQLite busy handler and browser timers.
	}
	return 0
}

// UploadIdleMilliseconds rounds up so a browser never expires an upload early.
func (l Limits) UploadIdleMilliseconds() int64 {
	ms := l.UploadIdleTimeout.Milliseconds()
	if l.UploadIdleTimeout%time.Millisecond != 0 {
		ms++
	}
	return ms
}

func (l Limits) WebTimeouts() map[string]int64 {
	return map[string]int64{
		"upload_idle_timeout":     l.UploadIdleMilliseconds(),
		"http_timeout":            l.HTTPTimeout.Milliseconds(),
		"web_signer_timeout":      l.WebSignerTimeout.Milliseconds(),
		"web_signer_auth_timeout": l.WebSignerAuthTimeout.Milliseconds(),
	}
}

func (l Limits) ClientValues() map[string]int64 {
	values := l.WebTimeouts()
	for key, value := range map[string]int64{
		"pdf_bytes":      int64(l.PDFBytes),
		"image_bytes":    int64(l.ImageBytes),
		"office_bytes":   int64(l.OfficeBytes),
		"text_bytes":     int64(l.TextBytes),
		"audio_bytes":    int64(l.AudioBytes),
		"video_bytes":    int64(l.VideoBytes),
		"message_bytes":  int64(l.MessageBytes),
		"inbox_bytes":    int64(l.InboxBytes),
		"answer_bytes":   int64(l.AnswerBytes),
		"search_bytes":   int64(l.SearchBytes),
		"image_pixels":   int64(l.ImagePixels),
		"temporary_ttl":  l.TemporaryTTL.Milliseconds(),
		"tick_retention": l.TickRetention.Milliseconds(),
	} {
		values[key] = value
	}
	return values
}

func (l Limits) FileLimit(kind string) int64 {
	switch kind {
	case "pdf":
		return l.PDFBytes
	case "image":
		return l.ImageBytes
	case "office":
		return l.OfficeBytes
	case "text":
		return l.TextBytes
	case "audio":
		return l.AudioBytes
	case "video":
		return l.VideoBytes
	}
	return 0
}
