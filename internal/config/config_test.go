package config

import (
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/caarlos0/env/v11"
)

func TestLoadNostrAuthZEN(t *testing.T) {
	t.Chdir(t.TempDir())
	const token = "fixture-service-credential"
	t.Setenv("NOSTR_AUTHZEN_TOKEN", token)
	t.Setenv("NOSTR_AUTHZEN_PDP_URL", "")
	t.Setenv("NOSTR_AUTHZEN_EVALUATION_URL", "https://auth.example/access/v1/evaluation")
	t.Setenv("NOSTR_AUTHZEN_CACHE_TTL", "")
	if err := os.Unsetenv("NOSTR_AUTHZEN_CACHE_TTL"); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load()
	if err != nil || cfg.NostrAuthZENToken != token || !cfg.NostrAuthZENConfigured() || cfg.NostrAuthZENCacheTTL != 10*time.Minute {
		t.Fatalf("expected configured AuthZEN and default cache TTL, got TTL %v and error %v", cfg.NostrAuthZENCacheTTL, err)
	}

	t.Setenv("NOSTR_AUTHZEN_CACHE_TTL", "0s")
	cfg, err = Load()
	if err != nil || cfg.NostrAuthZENCacheTTL != 0 {
		t.Fatalf("expected zero cache TTL, got %v and error %v", cfg.NostrAuthZENCacheTTL, err)
	}

	t.Setenv("NOSTR_AUTHZEN_CACHE_TTL", "-1s")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "NOSTR_AUTHZEN_CACHE_TTL") {
		t.Fatalf("expected a validation error for negative cache TTL, got %v", err)
	}
}

func TestAgentTickIntervalEnvironment(t *testing.T) {
	for _, test := range []struct {
		value string
		want  time.Duration
	}{
		{want: 2 * time.Hour},
		{value: "45m", want: 45 * time.Minute},
	} {
		settings := make(map[string]string)
		if test.value != "" {
			settings["AGENT_TICK_INTERVAL"] = test.value
		}
		var cfg Env
		if err := env.ParseWithOptions(&cfg, env.Options{Environment: settings}); err != nil || cfg.AgentTickInterval != test.want {
			t.Fatalf("interval from %q = %s, %v", test.value, cfg.AgentTickInterval, err)
		}
	}
}

func TestFFmpegEnvironment(t *testing.T) {
	for _, test := range []struct {
		value string
		want  bool
	}{
		{want: true},
		{value: "true", want: true},
		{value: "false", want: false},
	} {
		settings := make(map[string]string)
		if test.value != "" {
			settings["FFMPEG_ENABLED"] = test.value
		}
		var cfg Env
		if err := env.ParseWithOptions(&cfg, env.Options{Environment: settings}); err != nil || cfg.FFmpegEnabled != test.want {
			t.Fatalf("FFMPEG_ENABLED from %q = %t, %v", test.value, cfg.FFmpegEnabled, err)
		}
	}

	settings := map[string]string{"FFMPEG_ENABLED": "invalid"}
	if err := env.ParseWithOptions(&Env{}, env.Options{Environment: settings}); err == nil {
		t.Fatal("accepted invalid FFMPEG_ENABLED")
	}
}

func TestTelegramEnvironment(t *testing.T) {
	const telegramToken = "123456:abc_def-GHIJKLMNOPQRSTuvwxyz"
	const apiHash = "fixture-api-hash"
	oversizedAPIID := int64(1) << 31
	settings := map[string]string{"TELEGRAM_BOT_TOKEN": " " + telegramToken, "TELEGRAM_API_ID": "1234", "TELEGRAM_API_HASH": apiHash + " "}
	var cfg Env
	if err := env.ParseWithOptions(&cfg, env.Options{Environment: settings}); err != nil {
		t.Fatal(err)
	}
	if err := cfg.validateTelegram(); err != nil {
		t.Fatal(err)
	}
	if cfg.TelegramBotToken != telegramToken || cfg.TelegramAPIID != 1234 || cfg.TelegramAPIHash != apiHash {
		t.Fatal("bot credentials were not loaded")
	}
	for _, test := range []struct {
		name  string
		cfg   Env
		field string
	}{
		{name: "disabled"},
		{name: "disabled with application credentials", cfg: Env{TelegramAPIID: 1234, TelegramAPIHash: apiHash}},
		{name: "missing Telegram application ID", cfg: Env{TelegramBotToken: telegramToken, TelegramAPIHash: apiHash}, field: "TELEGRAM_API_ID"},
		{name: "out-of-range Telegram application ID", cfg: Env{TelegramBotToken: telegramToken, TelegramAPIID: int(oversizedAPIID)}, field: "TELEGRAM_API_ID"},
		{name: "missing Telegram application hash", cfg: Env{TelegramBotToken: telegramToken, TelegramAPIID: 1234}, field: "TELEGRAM_API_HASH"},
		{name: "invalid Telegram token", cfg: Env{TelegramBotToken: "fixture-invalid-token"}, field: "TELEGRAM_BOT_TOKEN"},
		{name: "invalid Telegram ID", cfg: Env{TelegramBotToken: "0:ABCDEFGHIJKLMNOPQRST"}, field: "TELEGRAM_BOT_TOKEN"},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := test.cfg.validateTelegram()
			if test.field == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.field) {
				t.Fatalf("expected a validation error for %s, got %v", test.field, err)
			}
			for _, value := range []string{test.cfg.TelegramBotToken, test.cfg.TelegramAPIHash} {
				if value != "" && strings.Contains(err.Error(), value) {
					t.Fatal("validation error includes a bot credential")
				}
			}
		})
	}
}

func TestLoggingEnvironment(t *testing.T) {
	var defaults Env
	if err := env.ParseWithOptions(&defaults, env.Options{Environment: map[string]string{}}); err != nil {
		t.Fatal(err)
	}
	if defaults.Debug || defaults.ConsoleLogLevel() != slog.LevelInfo || defaults.GluglogLevel != slog.LevelInfo || defaults.GluglogTenantID != "default" || defaults.GluglogEndpoint != "" {
		t.Fatal("unexpected logging defaults")
	}

	var cfg Env
	settings := map[string]string{
		"DEBUG": "true", "STD_LOG_LEVEL": "error", "LOG_FILE": "clara.jsonl",
		"GLUGLOG_ENDPOINT": "http://example.invalid", "GLUGLOG_TENANT_ID": "test", "GLUGLOG_LEVEL": "warn",
	}
	if err := env.ParseWithOptions(&cfg, env.Options{Environment: settings}); err != nil {
		t.Fatal(err)
	}
	if !cfg.Debug || cfg.ConsoleLogLevel() != slog.LevelDebug || cfg.GluglogLevel != slog.LevelWarn || cfg.GluglogTenantID != "test" || cfg.GluglogEndpoint != "http://example.invalid" || cfg.LogFile != "clara.jsonl" {
		t.Fatal("logging settings were not applied independently")
	}
	cfg.Debug = false
	if cfg.ConsoleLogLevel() != slog.LevelError {
		t.Fatal("standard log level was not respected")
	}
	cfg.StdLogLevel = "invalid"
	if cfg.ConsoleLogLevel() != slog.LevelInfo {
		t.Fatal("invalid standard log level did not fall back to INFO")
	}
}

func TestS3Environment(t *testing.T) {
	settings := map[string]string{
		"AWS_ACCESS_KEY_ID":     "legacy-key",
		"AWS_SECRET_ACCESS_KEY": "legacy-secret",
		"AWS_SESSION_TOKEN":     "legacy-token",
		"AWS_REGION":            "eu-west-1",
		"AWS_ENDPOINT_URL_S3":   "https://legacy.example.invalid",
	}
	options := env.Options{Environment: settings}
	var defaults Env
	if err := env.ParseWithOptions(&defaults, options); err != nil {
		t.Fatal(err)
	}
	if defaults.BlobBackend != "localfs" || defaults.S3Region != "us-east-1" || defaults.S3Endpoint != "" ||
		defaults.S3AccessKeyID != "" || defaults.S3SecretAccessKey != "" || defaults.S3SessionToken != "" ||
		defaults.S3UploadMode != "relay" || defaults.S3DownloadMode != "relay" || !defaults.S3CDNSigned || defaults.S3PresignTTL != 5*time.Minute {
		t.Fatal("unexpected S3 defaults")
	}

	settings["BLOB_BACKEND"] = "s3fs"
	settings["S3_ACCESS_KEY_ID"] = "fixture-key"
	settings["S3_SECRET_ACCESS_KEY"] = "fixture-secret"
	settings["S3_SESSION_TOKEN"] = "fixture-token"
	settings["S3_REGION"] = "auto"
	settings["S3_ENDPOINT"] = "https://s3.example.invalid"
	settings["S3_PUBLIC_ENDPOINT"] = "https://public-s3.example.invalid"
	settings["S3_CDN_URL"] = "https://cdn.example.invalid"
	settings["S3_CDN_SIGNED"] = "false"
	settings["S3_CDN_PUBLIC_BUCKET"] = "public-files"
	settings["S3_UPLOAD_MODE"] = "presigned"
	settings["S3_DOWNLOAD_MODE"] = "redirect"
	settings["S3_PRESIGN_TTL"] = "90s"
	var cfg Env
	if err := env.ParseWithOptions(&cfg, options); err != nil {
		t.Fatal(err)
	}
	if cfg.BlobBackend != "s3fs" || cfg.S3Region != "auto" || cfg.S3Endpoint != settings["S3_ENDPOINT"] ||
		cfg.S3AccessKeyID != settings["S3_ACCESS_KEY_ID"] || cfg.S3SecretAccessKey != settings["S3_SECRET_ACCESS_KEY"] ||
		cfg.S3SessionToken != settings["S3_SESSION_TOKEN"] || cfg.S3PublicEndpoint != settings["S3_PUBLIC_ENDPOINT"] ||
		cfg.S3CDNURL != settings["S3_CDN_URL"] || cfg.S3CDNSigned || cfg.S3CDNPublicBucket != settings["S3_CDN_PUBLIC_BUCKET"] ||
		cfg.S3UploadMode != "presigned" || cfg.S3DownloadMode != "redirect" || cfg.S3PresignTTL != 90*time.Second {
		t.Fatal("S3 settings were not applied")
	}
}
