package config

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"
	"github.com/joho/godotenv"
)

//go:generate go tool envdoc -types=Env -format dotenv -output ../../.env.example

type Env struct {
	// Listen is the HTTP listen address.
	Listen string `env:"LISTEN" envDefault:"127.0.0.1:8080"`
	// DataRoot holds the SQLite database and local Blob data.
	DataRoot string `env:"DATA_ROOT" envDefault:"./data"`
	// DatabaseURL selects a PostgreSQL database; SQLite is used when unset.
	DatabaseURL string `env:"DATABASE_URL" envDefault:""`
	// WebRoot overrides embedded browser assets with a directory.
	WebRoot string `env:"WEB_ROOT" envDefault:""`
	// Registration enables self-service signup.
	Registration bool `env:"ACCOUNT_REGISTRATION" envDefault:"false"`
	// SessionTTL is the lifetime of an issued bearer token.
	SessionTTL time.Duration `env:"SESSION_TTL" envDefault:"720h"`
	// ModelEndpoint is the base URL of the model endpoint.
	ModelEndpoint string `env:"MODEL_ENDPOINT" envDefault:""`
	// ModelAPIKey is sent only to the configured model endpoint.
	ModelAPIKey string `env:"MODEL_API_KEY" envDefault:""`
	// Model is the upstream model name.
	Model string `env:"MODEL" envDefault:""`
	// ModelProtocol is responses or completions.
	ModelProtocol string `env:"MODEL_PROTOCOL" envDefault:"responses"`
	// ModelDemo enables the deterministic local verification model.
	ModelDemo bool `env:"MODEL_DEMO" envDefault:"false"`
	// BillingCurrency optionally labels all model prices with a single currency.
	BillingCurrency string `env:"BILLING_CURRENCY" envDefault:""`
	// RequestLogBodyLimitBytes caps each stored request and response body.
	RequestLogBodyLimitBytes int `env:"REQUEST_LOG_BODY_LIMIT_BYTES" envDefault:"2097152"`
	// Debug enables debug logs on the console and in the optional log file.
	Debug bool `env:"DEBUG" envDefault:"false"`
	// StdLogLevel is the minimum severity written to local logs.
	StdLogLevel string `env:"STD_LOG_LEVEL" envDefault:"info"`
	// LogFile optionally receives a structured JSON copy of deployment logs.
	LogFile string `env:"LOG_FILE" envDefault:""`
	// GluglogEndpoint is the base HTTP URL of the optional remote log collector.
	GluglogEndpoint string `env:"GLUGLOG_ENDPOINT" envDefault:""`
	// GluglogTenantID selects the tenant used by the remote log collector.
	GluglogTenantID string `env:"GLUGLOG_TENANT_ID" envDefault:"default"`
	// GluglogLevel is the minimum severity sent to the remote log collector.
	GluglogLevel slog.Level `env:"GLUGLOG_LEVEL" envDefault:"info"`
	// SSHPrivateKey is a base64 OpenSSH private key produced by keygen.
	SSHPrivateKey string `env:"SECRETS_SSH_PRIVATE_KEY" envDefault:""`
	// BlobBackend is localfs or s3fs.
	BlobBackend string `env:"BLOB_BACKEND" envDefault:"localfs"`
	// S3Bucket holds immutable objects for this deployment.
	S3Bucket string `env:"S3_BUCKET" envDefault:""`
	// S3Endpoint is the path-style endpoint. Empty uses the regional Amazon S3 endpoint.
	S3Endpoint string `env:"S3_ENDPOINT" envDefault:""`
	// S3Region is the region used for S3 request signing.
	S3Region string `env:"S3_REGION" envDefault:"us-east-1"`
	// S3Prefix namespaces this deployment in its bucket.
	S3Prefix string `env:"S3_PREFIX" envDefault:"clara/"`
	// S3AccessKeyID identifies the credentials and is required for s3fs.
	S3AccessKeyID string `env:"S3_ACCESS_KEY_ID" envDefault:""`
	// S3SecretAccessKey signs S3 requests and is required for s3fs.
	S3SecretAccessKey string `env:"S3_SECRET_ACCESS_KEY" envDefault:""`
	// S3SessionToken is the optional session token for temporary S3 credentials.
	S3SessionToken string `env:"S3_SESSION_TOKEN" envDefault:""`
	// S3DownloadMode serves downloads through Clara (relay) or redirects the browser (redirect).
	S3DownloadMode string `env:"S3_DOWNLOAD_MODE" envDefault:"relay"`
	// S3UploadMode accepts uploads through Clara (relay) or authorizes direct S3 PUTs (presigned).
	S3UploadMode string `env:"S3_UPLOAD_MODE" envDefault:"relay"`
	// S3PublicEndpoint is the browser-reachable S3 API base URL. Empty uses the storage endpoint.
	S3PublicEndpoint string `env:"S3_PUBLIC_ENDPOINT" envDefault:""`
	// S3CDNURL is the browser-facing CDN base URL for redirected downloads.
	S3CDNURL string `env:"S3_CDN_URL" envDefault:""`
	// S3CDNSigned uses S3 query signatures for CDN downloads. False requires a separate public bucket.
	S3CDNSigned bool `env:"S3_CDN_SIGNED" envDefault:"true"`
	// S3CDNSigningHost overrides the host signed for a CDN that forwards a different upstream Host header.
	S3CDNSigningHost string `env:"S3_CDN_SIGNING_HOST" envDefault:""`
	// S3CDNPublicBucket is the separate delivery bucket for unsigned CDN downloads.
	S3CDNPublicBucket string `env:"S3_CDN_PUBLIC_BUCKET" envDefault:""`
	// S3PresignTTL is the lifetime of a presigned S3 request.
	S3PresignTTL time.Duration `env:"S3_PRESIGN_TTL" envDefault:"5m"`
	// BlobGrace is the minimum age of an unreferenced object before removal.
	BlobGrace time.Duration `env:"BLOB_GRACE" envDefault:"24h"`
	// TrashRetention is how long deleted files can be restored.
	TrashRetention time.Duration `env:"TRASH_RETENTION" envDefault:"168h"`
	// MaxFileBytes bounds a single uploaded or generated file.
	MaxFileBytes int64 `env:"MAX_FILE_BYTES" envDefault:"33554432"`
	// QuotaStorageBytes caps logical storage per account. Zero is unlimited.
	QuotaStorageBytes int64 `env:"QUOTA_STORAGE_BYTES" envDefault:"268435456"`
	// MaxConcurrentTurns caps running turns across the deployment.
	MaxConcurrentTurns int `env:"MAX_CONCURRENT_TURNS" envDefault:"8"`

	// SpeechHTTPURL is the Breeze TTS HTTP base URL; empty disables speech generation.
	SpeechHTTPURL string `env:"SPEECH_HTTP_URL" envDefault:""`

	// SpeechWSURL is the Breeze TTS WebSocket URL; empty discovers the port from the HTTP health endpoint.
	SpeechWSURL string `env:"SPEECH_WS_URL" envDefault:""`

	// SpeechVoices maps account-facing aliases to Breeze voice ids as a comma separated alias:voice_id list; aliases may use Unicode letters, numbers, marks, underscores and hyphens, while voice ids use ASCII letters, numbers, underscores and hyphens.
	SpeechVoices []string `env:"SPEECH_VOICES" envSeparator:"," envDefault:""`

	// SpeechDefaultVoice is the alias used when an account has not selected one; empty uses the first alias.
	SpeechDefaultVoice string `env:"SPEECH_DEFAULT_VOICE" envDefault:""`

	// SpeechInstruction is the default delivery direction sent to Breeze.
	SpeechInstruction string `env:"SPEECH_INSTRUCTION" envDefault:"Speak clearly and naturally."`

	// SpeechCFGScale is the default classifier-free guidance scale for speech generation.
	SpeechCFGScale float64 `env:"SPEECH_CFG_SCALE" envDefault:"1"`

	// SpeechSeed is the default deterministic speech sampling seed.
	SpeechSeed int `env:"SPEECH_SEED" envDefault:"42"`

	// SpeechRequestTimeout bounds one speech generation request.
	SpeechRequestTimeout time.Duration `env:"SPEECH_REQUEST_TIMEOUT" envDefault:"10m"`

	// SpeechMaxAudioBytes caps one generated PCM stream; zero means no application limit.
	SpeechMaxAudioBytes int64 `env:"SPEECH_MAX_AUDIO_BYTES" envDefault:"268435456"`
	// SecretsConfigKey encrypts stored integration credentials. It is required by the server and generated by keygen.
	SecretsConfigKey string `env:"SECRETS_CONFIG_KEY" envDefault:""`
	// TelegramBotToken enables the deployment's shared Telegram bot when set.
	TelegramBotToken string `env:"TELEGRAM_BOT_TOKEN" envDefault:""`
	// TelegramAPIBase is the Telegram Bot API endpoint.
	TelegramAPIBase string `env:"TELEGRAM_API_BASE" envDefault:"https://api.telegram.org"`
	// WeComBotID is the identifier of the deployment's shared enterprise WeChat AI bot.
	WeComBotID string `env:"WECOM_BOT_ID" envDefault:""`
	// WeComSecret is the enterprise WeChat AI bot secret. Set it together with WECOM_BOT_ID.
	WeComSecret string `env:"WECOM_SECRET" envDefault:""`
	// WeComSocketURL is the enterprise WeChat AI bot WebSocket endpoint.
	WeComSocketURL string `env:"WECOM_SOCKET_URL" envDefault:"wss://openws.work.weixin.qq.com"`
	// WeChatAPIBase overrides the WeChat iLink endpoint.
	WeChatAPIBase string `env:"WECHAT_API_BASE" envDefault:""`
	// WeChatCDNBase overrides the iLink CDN endpoint.
	WeChatCDNBase string `env:"WECHAT_CDN_BASE" envDefault:""`
	// OIDCProviders contains semicolon-separated name|issuer|client_id|client_secret records.
	OIDCProviders string `env:"OIDC_PROVIDERS" envDefault:""`
	// Passkeys enables WebAuthn on supported request origins.
	Passkeys bool `env:"ACCOUNT_PASSKEYS" envDefault:"false"`
	// SMTPAddr is the SMTP server host:port. Leave empty to disable self-service email changes.
	SMTPAddr string `env:"SMTP_ADDR" envDefault:""`
	// SMTPFrom is the sender address for account security mail.
	SMTPFrom string `env:"SMTP_FROM" envDefault:""`
	// SMTPUsername is the optional SMTP authentication user.
	SMTPUsername string `env:"SMTP_USERNAME" envDefault:""`
	// SMTPPassword is the optional SMTP authentication password.
	SMTPPassword string `env:"SMTP_PASSWORD" envDefault:""`
	// SMTPTLSMode selects starttls or tls (implicit TLS).
	SMTPTLSMode string `env:"SMTP_TLS_MODE" envDefault:"starttls"`
	// QuotaTokensPerMonth caps agent model tokens in the UTC billing month. Zero is unlimited.
	QuotaTokensPerMonth int64 `env:"QUOTA_TOKENS_PER_MONTH" envDefault:"0"`
	// QuotaConcurrentTurns limits active turns per account. Zero is unlimited.
	QuotaConcurrentTurns int `env:"QUOTA_RUNS_CONCURRENT" envDefault:"4"`
	// WebSessionKey signs short-lived file downloads. Generate it with keygen.
	WebSessionKey string `env:"WEB_SESSION_KEY" envDefault:""`
}

func (e Env) ConsoleLogLevel() slog.Level {
	if e.Debug {
		return slog.LevelDebug
	}
	var level slog.Level
	if err := level.UnmarshalText([]byte(e.StdLogLevel)); err != nil {
		return slog.LevelInfo
	}
	return level
}

func Load() (Env, error) {
	if err := godotenv.Load(); err != nil && !os.IsNotExist(err) {
		return Env{}, err
	}
	var cfg Env
	if err := env.Parse(&cfg); err != nil {
		return Env{}, err
	}
	if cfg.MaxConcurrentTurns < 1 || cfg.MaxFileBytes < 1 || cfg.BlobGrace <= 0 || cfg.TrashRetention <= 0 || cfg.SessionTTL <= 0 || cfg.QuotaStorageBytes < 0 || cfg.QuotaConcurrentTurns < 0 || cfg.QuotaTokensPerMonth < 0 || cfg.RequestLogBodyLimitBytes < 1 {
		return Env{}, fmt.Errorf("invalid runtime limits")
	}
	if err := cfg.validateChannelBots(); err != nil {
		return Env{}, err
	}
	return cfg, nil
}

var telegramBotToken = regexp.MustCompile(`^([0-9]+):[A-Za-z0-9_-]{20,}$`)

func (e *Env) validateChannelBots() error {
	e.TelegramBotToken = strings.TrimSpace(e.TelegramBotToken)
	e.WeComBotID = strings.TrimSpace(e.WeComBotID)
	e.WeComSecret = strings.TrimSpace(e.WeComSecret)
	if (e.WeComBotID == "") != (e.WeComSecret == "") {
		return errors.New("WECOM_BOT_ID and WECOM_SECRET must be set together")
	}
	if e.TelegramBotToken != "" {
		match := telegramBotToken.FindStringSubmatch(e.TelegramBotToken)
		if match == nil {
			return errors.New("TELEGRAM_BOT_TOKEN must be a Telegram Bot API token")
		}
		id, err := strconv.ParseInt(match[1], 10, 64)
		if err != nil || id < 1 {
			return errors.New("TELEGRAM_BOT_TOKEN must contain a valid bot ID")
		}
	}
	return nil
}
