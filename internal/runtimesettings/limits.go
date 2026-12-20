package runtimesettings

import (
	"cmp"
	"maps"
	"reflect"
	"strings"
	"time"

	"clara/internal/apperror"
)

// Limits contains scalar overrides only. Zero inherits from the parent or the
// built-in default. Keep it comparable so snapshots and transactions stay isolated.
type Limits struct {
	PDFBytes              int64         `json:"pdf_bytes,omitzero"`
	ImageBytes            int64         `json:"image_bytes,omitzero"`
	OfficeBytes           int64         `json:"office_bytes,omitzero"`
	TextBytes             int64         `json:"text_bytes,omitzero"`
	AudioBytes            int64         `json:"audio_bytes,omitzero"`
	VideoBytes            int64         `json:"video_bytes,omitzero"`
	TreeBytes             int           `json:"tree_bytes,omitzero"`
	TreeEntries           int           `json:"tree_entries,omitzero"`
	MessageBytes          int           `json:"message_bytes,omitzero"`
	AnswerBytes           int           `json:"answer_bytes,omitzero"`
	QuoteChars            int           `json:"quote_chars,omitzero"`
	HistoryBytes          int           `json:"history_bytes,omitzero"`
	SearchBytes           int           `json:"search_bytes,omitzero"`
	WikiBytes             int           `json:"wiki_bytes,omitzero"`
	ToolTimeout           time.Duration `json:"tool_timeout,omitzero"`
	TaskWait              time.Duration `json:"task_wait,omitzero"`
	TaskConcurrency       int           `json:"task_concurrency,omitzero"`
	ParallelTools         int           `json:"parallel_tools,omitzero"`
	OutputBytes           int           `json:"output_bytes,omitzero"`
	CommandCount          int           `json:"command_count,omitzero"`
	CommandTimeout        time.Duration `json:"command_timeout,omitzero"`
	LocalCommandTimeout   time.Duration `json:"local_command_timeout,omitzero"`
	SSHCommandTimeout     time.Duration `json:"ssh_command_timeout,omitzero"`
	DesktopCommandTimeout time.Duration `json:"desktop_command_timeout,omitzero"`
	ImagePixels           int           `json:"image_pixels,omitzero"`
	MailBytes             int           `json:"mail_bytes,omitzero"`
	InboxBytes            int           `json:"inbox_bytes,omitzero"`
	TickTimeout           time.Duration `json:"tick_timeout,omitzero"`
	TickRetention         time.Duration `json:"tick_retention,omitzero"`
	TemporaryTTL          time.Duration `json:"temporary_ttl,omitzero"`
}

type ToolLimits struct {
	WebQueryRunes int           `json:"web_query_runes,omitzero"`
	WebResults    int           `json:"web_results,omitzero"`
	OCRPages      int           `json:"ocr_pages,omitzero"`
	OCRTimeout    time.Duration `json:"ocr_timeout,omitzero"`
	SpeechBytes   int           `json:"speech_bytes,omitzero"`
	ASRBytes      int           `json:"asr_bytes,omitzero"`
	ASRSeconds    int           `json:"asr_seconds,omitzero"`
}

func (l ToolLimits) Effective() ToolLimits {
	return ToolLimits{
		WebQueryRunes: cmp.Or(l.WebQueryRunes, 1024),
		WebResults:    cmp.Or(l.WebResults, 50),
		OCRPages:      cmp.Or(l.OCRPages, 5),
		OCRTimeout:    cmp.Or(l.OCRTimeout, 10*time.Minute),
		SpeechBytes:   cmp.Or(l.SpeechBytes, 16000),
		ASRBytes:      cmp.Or(l.ASRBytes, 32<<20),
		ASRSeconds:    cmp.Or(l.ASRSeconds, 600),
	}
}

func (l ToolLimits) Entries() map[string]int64             { return entries(l) }
func (l *ToolLimits) Apply(changes map[string]int64) error { return applyLimits(l, changes) }

type ModelLimits struct {
	InputImages       int `json:"input_images,omitzero"`
	ImageOutputPixels int `json:"image_output_pixels,omitzero"`
	ImageEdge         int `json:"image_edge,omitzero"`
}

func (l ModelLimits) Effective() ModelLimits {
	return ModelLimits{
		InputImages:       cmp.Or(l.InputImages, 32),
		ImageOutputPixels: cmp.Or(l.ImageOutputPixels, 4000000),
		ImageEdge:         cmp.Or(l.ImageEdge, 3072),
	}
}

func (l ModelLimits) Entries() map[string]int64             { return entries(l) }
func (l *ModelLimits) Apply(changes map[string]int64) error { return applyLimits(l, changes) }

func (l ToolLimits) ForKind(kind string) ToolLimits {
	switch kind {
	case "search":
		return ToolLimits{WebQueryRunes: l.WebQueryRunes, WebResults: l.WebResults}
	case "document":
		return ToolLimits{OCRPages: l.OCRPages, OCRTimeout: l.OCRTimeout}
	case "speech":
		return ToolLimits{SpeechBytes: l.SpeechBytes}
	case "asr":
		return ToolLimits{ASRBytes: l.ASRBytes, ASRSeconds: l.ASRSeconds}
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
	command := cmp.Or(l.CommandTimeout, 30*time.Minute)
	return Limits{
		PDFBytes:              cmp.Or(l.PDFBytes, v.Storage.MaxFileBytes),
		ImageBytes:            cmp.Or(l.ImageBytes, v.Storage.MaxFileBytes),
		OfficeBytes:           cmp.Or(l.OfficeBytes, v.Storage.MaxFileBytes),
		TextBytes:             cmp.Or(l.TextBytes, v.Storage.MaxFileBytes),
		AudioBytes:            cmp.Or(l.AudioBytes, v.Storage.MaxFileBytes),
		VideoBytes:            cmp.Or(l.VideoBytes, v.Storage.MaxFileBytes),
		TreeBytes:             cmp.Or(l.TreeBytes, 512<<20),
		TreeEntries:           cmp.Or(l.TreeEntries, 100000),
		MessageBytes:          cmp.Or(l.MessageBytes, 512<<10),
		AnswerBytes:           cmp.Or(l.AnswerBytes, 32<<10),
		QuoteChars:            cmp.Or(l.QuoteChars, 8192),
		HistoryBytes:          cmp.Or(l.HistoryBytes, 4<<20),
		SearchBytes:           cmp.Or(l.SearchBytes, 8192),
		WikiBytes:             cmp.Or(l.WikiBytes, 1<<20),
		ToolTimeout:           cmp.Or(l.ToolTimeout, 10*time.Minute),
		TaskWait:              cmp.Or(l.TaskWait, 10*time.Minute),
		TaskConcurrency:       cmp.Or(l.TaskConcurrency, 500),
		ParallelTools:         cmp.Or(l.ParallelTools, 5),
		OutputBytes:           cmp.Or(l.OutputBytes, 512<<10),
		CommandCount:          cmp.Or(l.CommandCount, 10000),
		CommandTimeout:        command,
		LocalCommandTimeout:   cmp.Or(l.LocalCommandTimeout, command),
		SSHCommandTimeout:     cmp.Or(l.SSHCommandTimeout, command),
		DesktopCommandTimeout: cmp.Or(l.DesktopCommandTimeout, command),
		ImagePixels:           cmp.Or(l.ImagePixels, 32000000),
		MailBytes:             cmp.Or(l.MailBytes, 1<<20),
		InboxBytes:            cmp.Or(l.InboxBytes, 512<<10),
		TickTimeout:           cmp.Or(l.TickTimeout, 30*time.Minute),
		TickRetention:         cmp.Or(l.TickRetention, 7*24*time.Hour),
		TemporaryTTL:          cmp.Or(l.TemporaryTTL, 24*time.Hour),
	}
}

// RPCs use the same stable keys as the stored JSON. Only the settings editor
// needs this conversion. Tools consume typed values directly.
func (l Limits) Entries() map[string]int64 { return entries(l) }

type limitSet interface {
	Limits | ToolLimits | ModelLimits
}

func entries[T limitSet](l T) map[string]int64 {
	fields := reflect.ValueOf(l)
	values := make(map[string]int64, fields.NumField())
	for i := range fields.NumField() {
		if n := fields.Field(i).Int(); n != 0 {
			key, _, _ := strings.Cut(fields.Type().Field(i).Tag.Get("json"), ",")
			values[key] = n
		}
	}
	return values
}

func (l *Limits) Apply(changes map[string]int64) error {
	// Older administration pages send retired and relocated keys on every save.
	changes = maps.Clone(changes)
	for key := range changes {
		switch key {
		case "office_expanded_bytes", "question_count", "question_options",
			"web_query_runes", "web_results", "ocr_pages", "ocr_timeout", "speech_bytes", "asr_bytes", "asr_seconds",
			"input_images", "image_output_pixels", "image_edge":
			delete(changes, key)
		}
	}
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
		expiresInMS := key == "tick_retention" || key == "temporary_ttl"
		if value < 0 || fields.Field(i).OverflowInt(value) || expiresInMS && value > 0 && value < int64(time.Millisecond) {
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

func (l Limits) ClientValues() map[string]int64 {
	return map[string]int64{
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
		"wiki_bytes":     int64(l.WikiBytes),
		"image_pixels":   int64(l.ImagePixels),
		"temporary_ttl":  l.TemporaryTTL.Milliseconds(),
		"tick_retention": l.TickRetention.Milliseconds(),
	}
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
