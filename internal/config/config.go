package config

import (
	"errors"
	"log/slog"
	"math"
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
	// BillingCurrency is the required three-letter currency code for model billing.
	BillingCurrency string `env:"BILLING_CURRENCY" envDefault:"CNY"`
	// PaymentDebugEnabled enables simulated payments and refunds for this deployment.
	PaymentDebugEnabled bool `env:"PAYMENT_DEBUG_ENABLED" envDefault:"false"`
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

	// SpeechHTTPURL is the Breeze TTS HTTP base URL; empty disables speech generation.
	SpeechHTTPURL string `env:"SPEECH_HTTP_URL" envDefault:""`

	// SpeechWSURL is the Breeze TTS WebSocket URL (http, https, ws, or wss); empty discovers the port from the HTTP health endpoint.
	SpeechWSURL string `env:"SPEECH_WS_URL" envDefault:""`

	// WebSearchProvider selects openserp or deepseek. Leave empty to disable the web tools.
	WebSearchProvider string `env:"WEB_SEARCH_PROVIDER" envDefault:""`
	// WebSearchOpenSERPBaseURL is the OpenSERP base URL, required when openserp is selected.
	WebSearchOpenSERPBaseURL string `env:"WEB_SEARCH_OPENSERP_BASE_URL" envDefault:""`
	// WebSearchDeepSeekBaseURL is the base URL of the DeepSeek Search and Fetch API.
	WebSearchDeepSeekBaseURL string `env:"WEB_SEARCH_DEEPSEEK_API_BASE_URL" envDefault:"https://api.deepseek.com"`
	// WebSearchDeepSeekAPIKey is the Bearer token used by the DeepSeek Search and Fetch API.
	WebSearchDeepSeekAPIKey string `env:"WEB_SEARCH_DEEPSEEK_API_KEY" envDefault:""`
	// WebSearchFetchEnabled enables web_fetch for the selected provider.
	WebSearchFetchEnabled bool `env:"WEB_SEARCH_FETCH_ENABLE" envDefault:"false"`
	// AgentTickInterval is the default delay between background checks by the personal Agent.
	AgentTickInterval time.Duration `env:"AGENT_TICK_INTERVAL" envDefault:"2h"`

	// SecretsConfigKey encrypts stored integration credentials and SSH keys. It is required by the server and generated by keygen.
	SecretsConfigKey string `env:"SECRETS_CONFIG_KEY" envDefault:""`
	// TelegramBotToken enables the deployment's shared Telegram bot when set.
	TelegramBotToken string `env:"TELEGRAM_BOT_TOKEN" envDefault:""`
	// TelegramAPIID is the MTProto application ID from my.telegram.org.
	TelegramAPIID int `env:"TELEGRAM_API_ID" envDefault:"0"`
	// TelegramAPIHash is the MTProto application hash from my.telegram.org.
	TelegramAPIHash string `env:"TELEGRAM_API_HASH" envDefault:""`
	// WeChatAPIBase overrides the WeChat iLink endpoint.
	WeChatAPIBase string `env:"WECHAT_API_BASE" envDefault:""`
	// WeChatCDNBase overrides the iLink CDN endpoint.
	WeChatCDNBase string `env:"WECHAT_CDN_BASE" envDefault:""`
	// OIDCProviders contains semicolon-separated name|issuer|client_id|client_secret records.
	OIDCProviders string `env:"OIDC_PROVIDERS" envDefault:""`
	// Nostr enables sign-in and account creation with NIP-98 HTTP Auth.
	Nostr bool `env:"ACCOUNT_NOSTR" envDefault:"false"`
	// NostrAuthZENPDPURL is the AuthZEN origin used for endpoint discovery. Set this or NostrAuthZENEvaluationURL.
	NostrAuthZENPDPURL string `env:"NOSTR_AUTHZEN_PDP_URL" envDefault:""`
	// NostrAuthZENEvaluationURL is the full AuthZEN evaluation endpoint and bypasses discovery.
	NostrAuthZENEvaluationURL string `env:"NOSTR_AUTHZEN_EVALUATION_URL" envDefault:""`
	// NostrAuthZENToken is the service Bearer token issued by the AuthZEN gateway.
	NostrAuthZENToken string `env:"NOSTR_AUTHZEN_TOKEN" envDefault:""`
	// NostrAuthZENTimeout is the total time allowed for a gateway check, including discovery.
	NostrAuthZENTimeout time.Duration `env:"NOSTR_AUTHZEN_TIMEOUT" envDefault:"2s"`
	// NostrAuthZENCacheTTL is how long completed gateway decisions are cached. Set it to 0s to disable decision caching.
	NostrAuthZENCacheTTL time.Duration `env:"NOSTR_AUTHZEN_CACHE_TTL" envDefault:"10m"`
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
	// WebSessionKey signs short-lived file downloads. Generate it with keygen.
	WebSessionKey string `env:"WEB_SESSION_KEY" envDefault:""`

	// Programmatic defaults for services constructed without a runtime settings store.
	Registration         bool
	SessionTTL           time.Duration
	TrashRetention       time.Duration
	MaxFileBytes         int64
	QuotaStorageBytes    int64
	SpeechVoices         []string
	SpeechDefaultVoice   string
	SpeechInstruction    string
	SpeechCFGScale       float64
	SpeechSeed           int
	SpeechRequestTimeout time.Duration
	SpeechMaxAudioBytes  int64
}

func (e Env) NostrAuthZENConfigured() bool {
	return e.NostrAuthZENToken != "" && ((e.NostrAuthZENPDPURL != "") != (e.NostrAuthZENEvaluationURL != ""))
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
	// The tagged value prefills the generated example. The server requires explicit configuration.
	cfg.BillingCurrency = os.Getenv("BILLING_CURRENCY")
	if cfg.BlobGrace <= 0 {
		return Env{}, errors.New("BLOB_GRACE must be positive")
	}
	if cfg.AgentTickInterval < time.Millisecond {
		return Env{}, errors.New("AGENT_TICK_INTERVAL must be at least 1ms")
	}
	if cfg.NostrAuthZENTimeout <= 0 {
		return Env{}, errors.New("NOSTR_AUTHZEN_TIMEOUT must be positive")
	}
	if cfg.NostrAuthZENCacheTTL < 0 {
		return Env{}, errors.New("NOSTR_AUTHZEN_CACHE_TTL must be zero or positive")
	}
	if err := cfg.validateTelegram(); err != nil {
		return Env{}, err
	}
	return cfg, nil
}

var telegramBotToken = regexp.MustCompile(`^([0-9]+):[A-Za-z0-9_-]{20,}$`)

func (e *Env) validateTelegram() error {
	e.TelegramBotToken = strings.TrimSpace(e.TelegramBotToken)
	e.TelegramAPIHash = strings.TrimSpace(e.TelegramAPIHash)
	if e.TelegramBotToken == "" {
		return nil
	}
	match := telegramBotToken.FindStringSubmatch(e.TelegramBotToken)
	if match == nil {
		return errors.New("TELEGRAM_BOT_TOKEN must be a Telegram bot token")
	}
	id, err := strconv.ParseInt(match[1], 10, 64)
	if err != nil || id < 1 {
		return errors.New("TELEGRAM_BOT_TOKEN must contain a valid bot ID")
	}
	if e.TelegramAPIID < 1 || e.TelegramAPIID > math.MaxInt32 {
		return errors.New("TELEGRAM_API_ID must be a positive 32-bit integer")
	}
	if e.TelegramAPIHash == "" {
		return errors.New("TELEGRAM_API_HASH is required when Telegram is enabled")
	}
	return nil
}
