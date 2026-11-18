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
		defaults.S3AccessKeyID != "" || defaults.S3SecretAccessKey != "" || defaults.S3SessionToken != "" {
		t.Fatal("unexpected S3 defaults")
	}

	settings["BLOB_BACKEND"] = "s3fs"
	settings["S3_ACCESS_KEY_ID"] = "fixture-key"
	settings["S3_SECRET_ACCESS_KEY"] = "fixture-secret"
	settings["S3_SESSION_TOKEN"] = "fixture-token"
	settings["S3_REGION"] = "auto"
	settings["S3_ENDPOINT"] = "https://s3.example.invalid"
	var cfg Env
	if err := env.ParseWithOptions(&cfg, options); err != nil {
		t.Fatal(err)
	}
	if cfg.BlobBackend != "s3fs" || cfg.S3Region != "auto" || cfg.S3Endpoint != settings["S3_ENDPOINT"] ||
		cfg.S3AccessKeyID != settings["S3_ACCESS_KEY_ID"] || cfg.S3SecretAccessKey != settings["S3_SECRET_ACCESS_KEY"] ||
		cfg.S3SessionToken != settings["S3_SESSION_TOKEN"] {
		t.Fatal("S3 settings were not applied")
	}
}
