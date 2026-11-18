package config

import (
	"log/slog"
	"testing"

	"github.com/caarlos0/env/v11"
)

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
