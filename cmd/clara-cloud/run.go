package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	ent "clara/ent/cloud"
	"clara/internal/agent"
	demomodel "clara/internal/agent/demo"
	"clara/internal/audit"
	"clara/internal/auth"
	"clara/internal/authzen"
	"clara/internal/billing"
	"clara/internal/blob"
	"clara/internal/calendar"
	"clara/internal/channel"
	"clara/internal/config"
	"clara/internal/container"
	"clara/internal/device"
	"clara/internal/knowledge"
	"clara/internal/logging"
	"clara/internal/relay"
	"clara/internal/requestlog"
	"clara/internal/runtimesettings"
	"clara/internal/secret"
	"clara/internal/server"
	store "clara/internal/store/cloud"
	"clara/internal/toolchannel"
	"github.com/gofrs/flock"
	"github.com/samber/do/v2"
)

func run(args []string) error {
	const usage = "clara-cloud [server [--demo] | keygen | admin EMAIL]"
	const serverUsage = "clara-cloud server [--demo]"
	command := "server"
	if len(args) > 0 {
		command, args = args[0], args[1:]
	}
	var demo bool
	switch command {
	case "help", "--help":
		fmt.Println("Usage: " + usage)
		fmt.Println("  admin EMAIL  Grant administrator access to an existing account.")
		return nil
	case "keygen":
		if len(args) != 0 {
			return errors.New("usage: " + usage)
		}
		return keygen()
	case "server":
		switch {
		case len(args) == 0:
		case len(args) == 1 && args[0] == "--demo":
			demo = true
		case len(args) == 1 && args[0] == "--help":
			fmt.Println("Usage: " + serverUsage)
			fmt.Println("  --demo  Use the deterministic test model for the Agent.")
			return nil
		default:
			return errors.New("usage: " + serverUsage)
		}
	case "admin":
		if len(args) != 1 {
			return errors.New("usage: " + usage)
		}
	default:
		return errors.New("usage: " + usage)
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch command {
	case "admin":
		database, err := store.Open(ctx, databaseConfig(cfg))
		if err != nil {
			return err
		}
		defer database.Close()
		return (auth.Service{DB: database, Config: cfg}).Promote(ctx, args[0])
	default:
		return serve(ctx, cfg, demo)
	}
}

func databaseConfig(cfg config.Env) store.Config {
	return store.Config{DataRoot: cfg.DataRoot, DatabaseURL: cfg.DatabaseURL}
}

type idleBody struct {
	io.ReadCloser
	control *http.ResponseController
	timeout time.Duration
}

func (b *idleBody) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return b.ReadCloser.Read(p)
	}
	if b.control.SetReadDeadline(time.Now().Add(b.timeout)) == nil {
		defer b.control.SetReadDeadline(time.Time{})
	}
	// Empty reads must not renew the interval. Processing a received block is
	// outside the read budget.
	for {
		n, err := b.ReadCloser.Read(p)
		if n != 0 || err != nil {
			return n, err
		}
	}
}

func withBodyTimeout(next http.Handler, settings *runtimesettings.Store) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		// These handlers choose the model or channel budget independently.
		owned := path == "/api/desktop/tools" || path == "/api/desktop/responses" ||
			strings.HasPrefix(path, "/api/v1/") || strings.HasSuffix(path, "/RecognizeSpeech")
		if !owned && r.Body != nil && r.Body != http.NoBody {
			r.Body = &idleBody{r.Body, http.NewResponseController(w), settings.Limits().HTTPTimeout}
		}
		next.ServeHTTP(w, r)
	})
}

func serve(ctx context.Context, cfg config.Env, demo bool) error {
	credentials, err := secret.New(cfg.SecretsConfigKey)
	if err != nil {
		return err
	}
	if credentials == nil {
		return errors.New("SECRETS_CONFIG_KEY is required to start the server")
	}
	cfg.BillingCurrency = strings.ToUpper(strings.TrimSpace(cfg.BillingCurrency))
	if len(cfg.BillingCurrency) != 3 || strings.ContainsFunc(cfg.BillingCurrency, func(c rune) bool { return c < 'A' || c > 'Z' }) {
		return errors.New("BILLING_CURRENCY must be explicitly set to a three-letter currency code")
	}
	if err := os.MkdirAll(cfg.DataRoot, 0700); err != nil {
		return err
	}
	lock := flock.New(filepath.Join(cfg.DataRoot, "server.lock"))
	locked, err := lock.TryLock()
	if err != nil {
		return err
	}
	if !locked {
		return errors.New("another workspace server owns this data directory")
	}
	defer lock.Close()
	var liveSettings atomic.Pointer[runtimesettings.Store]
	logger, flush, err := logging.NewWithHTTPTimeout(cfg, func() time.Duration { return liveSettings.Load().Limits().HTTPTimeout })
	if err != nil {
		return err
	}
	previousLogger := slog.Default()
	previousLogOutput, previousLogFlags := log.Writer(), log.Flags()
	slog.SetDefault(logger)
	defer func() {
		slog.SetDefault(previousLogger)
		log.SetOutput(previousLogOutput)
		log.SetFlags(previousLogFlags)
		flush()
	}()
	logger.Info("logger initialized", "debug", cfg.Debug, "console_level", cfg.ConsoleLogLevel().String(),
		"remote", strings.TrimSpace(cfg.GluglogEndpoint) != "", "remote_level", cfg.GluglogLevel.String(), "log_file", cfg.LogFile != "")
	injector := do.New()
	do.ProvideValue(injector, cfg)
	do.Provide(injector, func(i do.Injector) (*store.Store, error) {
		return store.InitializeServer(ctx, databaseConfig(do.MustInvoke[config.Env](i)))
	})
	do.Provide(injector, func(i do.Injector) (*blob.Store, error) {
		database, err := do.Invoke[*store.Store](i)
		if err != nil {
			return nil, err
		}
		return blob.New(ctx, database, do.MustInvoke[config.Env](i))
	})
	do.Provide(injector, func(i do.Injector) (*device.Service, error) {
		database, err := do.Invoke[*store.Store](i)
		if err != nil {
			return nil, err
		}
		return device.New(database, credentials)
	})
	database, err := do.Invoke[*store.Store](injector)
	if err != nil {
		return err
	}
	defer database.Close()
	accountBilling := billing.Service{
		DB: database, Secrets: credentials, Currency: cfg.BillingCurrency, Debug: cfg.PaymentDebugEnabled,
	}
	if err := accountBilling.EnsureCurrency(ctx); err != nil {
		return err
	}
	settings, err := runtimesettings.Open(ctx, database)
	if err != nil {
		return err
	}
	liveSettings.Store(settings)
	accountBilling.Settings = settings
	objects, err := do.Invoke[*blob.Store](injector)
	if err != nil {
		return err
	}
	defer objects.Close()
	objects.UseRuntimeSettings(settings)
	devices, err := do.Invoke[*device.Service](injector)
	if err != nil {
		return err
	}
	containers, err := container.New(ctx, database, objects, filepath.Join(cfg.DataRoot, "containers"))
	if err != nil {
		return err
	}
	defer containers.Close()
	devices.Settings = settings
	devices.Containers = containers
	devices.SetSSHEnabled(settings.Account().SSHEnabled)
	defer devices.SetSSHEnabled(false)
	logger.Debug("storage initialized", "blob_backend", cfg.BlobBackend)
	agents := agent.New(database, objects, devices, nil, settings.Agent().MaxConcurrentTurns, logger)
	agents.Settings = settings
	agents.ToolChannels = &toolchannel.Service{Wallet: accountBilling, Secrets: credentials, Settings: settings}
	personalCalendar := calendar.New(database)
	agents.Calendar = personalCalendar
	pages := knowledge.New(database, objects)
	agents.Knowledge = pages
	agents.AutomationSecrets = credentials
	agents.ImageReferenceSecrets = credentials
	channels, err := channel.New(database, objects, agents.Conversations, cfg, logger)
	if err != nil {
		return err
	}
	if err := channels.Prepare(ctx); err != nil {
		return fmt.Errorf("prepare chat channels: %w", err)
	}
	agents.ChannelTyping = channels.TrackTyping
	agents.AwaitChannelDelivery = channels.AwaitDelivery
	admission, err := authzen.New(ctx, cfg, settings)
	if err != nil {
		return err
	}
	defer admission.Close()
	authentication := auth.Service{DB: database, Blobs: objects, Config: cfg, Settings: settings, AuthZEN: admission}
	oidc, err := auth.NewOIDC(authentication, cfg)
	if err != nil {
		return err
	}
	passkeys, err := auth.NewPasskeys(authentication, cfg, credentials)
	if err != nil {
		return err
	}
	emailChanges, err := auth.NewEmailChanges(authentication, cfg)
	if err != nil {
		return err
	}
	relays, err := relay.New(database, authentication, cfg, logger)
	if err != nil {
		return err
	}
	defer relays.Close()
	relays.ModelDemo = demo
	logs := requestlog.New(database)
	if err := logs.Recover(ctx); err != nil {
		return err
	}
	agents.ListModels = relays.Models
	agents.SelectModel = relays.SelectModel
	if demo {
		agents.Model = demomodel.Fixture{}
	} else {
		agents.ResolveModel = relays.AgentModel
	}
	if err := agents.Context.Recover(ctx); err != nil {
		return err
	}
	if err := agents.Scheduler.RecoverStoppingTurns(ctx); err != nil {
		return err
	}
	if err := agents.Conversations.PruneTemporaryConversations(ctx); err != nil {
		return err
	}
	logger.Debug("services initialized", "model_demo", demo,
		"oidc_enabled", cfg.OIDCProviders != "", "max_concurrent_turns", settings.Agent().MaxConcurrentTurns)
	app := &server.Server{
		Billing: &accountBilling,
		Relay:   relays, OIDC: oidc, Passkeys: passkeys, EmailChanges: emailChanges,
		Channels: channels, Agents: agents, Auth: authentication, Blobs: objects, Calendar: personalCalendar,
		Containers: containers, Devices: devices, Knowledge: pages, Log: logger,
	}
	handler := app.Handler(cfg)
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		logger.Error("HTTP listen failed", "error_type", fmt.Sprintf("%T", err))
		return err
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var workers sync.WaitGroup
	startWorker := func(name string, run func(context.Context)) {
		workers.Go(func() {
			logger.Debug("worker started", "worker", name)
			defer logger.Debug("worker stopped", "worker", name)
			run(runCtx)
		})
	}
	startWorker("billing", func(ctx context.Context) { accountBilling.Run(ctx, logger) })
	startWorker("device_status", func(ctx context.Context) { devices.RunStatusMonitor(ctx, logger) })
	startWorker("agent", agents.Workers.Run)
	startWorker("automation", agents.Automation.Run)
	startWorker("automation_imap", agents.Automation.RunIMAP)
	startWorker("agent_tick", agents.Ticks.Run)
	startWorker("channel", channels.Run)
	startWorker("archives", func(ctx context.Context) { objects.RunArchives(ctx, logger) })
	startWorker("transfers", func(runCtx context.Context) {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for runCtx.Err() == nil {
			if err := objects.CleanTransfers(runCtx, time.Now()); err != nil && runCtx.Err() == nil {
				logger.Warn("transfer cleanup failed", "error_type", fmt.Sprintf("%T", err))
			}
			select {
			case <-ticker.C:
			case <-runCtx.Done():
				return
			}
		}
	})
	if emailChanges != nil {
		startWorker("account security mail", func(runCtx context.Context) {
			ticker := time.NewTicker(time.Minute)
			defer ticker.Stop()
			for runCtx.Err() == nil {
				if err := emailChanges.DeliverNotifications(store.WithoutDebugLogging(runCtx)); err != nil && runCtx.Err() == nil {
					logger.Warn("account security notification delivery failed", "error_type", fmt.Sprintf("%T", err))
				}
				select {
				case <-ticker.C:
				case <-runCtx.Done():
					return
				}
			}
		})
	}
	startWorker("maintenance", func(runCtx context.Context) {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for runCtx.Err() == nil {
			started := time.Now()
			if err := objects.PurgeExpiredTrash(runCtx, started); err != nil && runCtx.Err() == nil {
				logger.Warn("trash cleanup failed", "error_type", fmt.Sprintf("%T", err))
			}
			if err := agents.Subscriptions.Prune(runCtx, started); err != nil && runCtx.Err() == nil {
				logger.Warn("Agent heartbeat history cleanup failed", "error_type", fmt.Sprintf("%T", err))
			}
			if err := objects.CleanUnreferenced(runCtx, started.Add(-cfg.BlobGrace)); err != nil && runCtx.Err() == nil {
				logger.Warn("blob cleanup failed", "error_type", fmt.Sprintf("%T", err))
			}
			if err := authentication.PruneCredentials(runCtx, started); err != nil && runCtx.Err() == nil {
				logger.Warn("session and login grant cleanup failed", "error_type", fmt.Sprintf("%T", err))
			}
			if err := database.Write(runCtx, func(tx *ent.Tx) error { return logs.Prune(runCtx, tx) }); err != nil && runCtx.Err() == nil {
				logger.Warn("request log cleanup failed", "error_type", fmt.Sprintf("%T", err))
			}
			if err := audit.Prune(runCtx, database); err != nil && runCtx.Err() == nil {
				logger.Warn("audit cleanup failed", "error_type", fmt.Sprintf("%T", err))
			}
			if runCtx.Err() == nil {
				logger.Debug("maintenance pass finished", "duration", time.Since(started))
			}
			select {
			case <-ticker.C:
				if err := agents.Conversations.PruneTemporaryConversations(runCtx); err != nil && runCtx.Err() == nil {
					logger.Warn("temporary conversation cleanup failed", "error_type", fmt.Sprintf("%T", err))
				}
			case <-runCtx.Done():
				return
			}
		}
	})
	httpServer := &http.Server{
		Addr:        cfg.Listen,
		Handler:     withBodyTimeout(handler, settings),
		ErrorLog:    slog.NewLogLogger(logger.Handler(), slog.LevelError),
		BaseContext: func(net.Listener) context.Context { return runCtx },

		IdleTimeout: 90 * time.Second,
	}
	shutdownDone := make(chan struct{})
	context.AfterFunc(runCtx, func() {
		defer close(shutdownDone)
		logger.Info("Clara server shutting down")
		shutdown, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if err := httpServer.Shutdown(shutdown); err != nil {
			logger.Warn("HTTP shutdown failed", "error_type", fmt.Sprintf("%T", err))
			_ = httpServer.Close()
		}
	})
	logger.Info("Clara server listening", "address", listener.Addr().String())
	err = httpServer.Serve(listener)
	cancel()
	<-shutdownDone
	workers.Wait()
	if errors.Is(err, http.ErrServerClosed) {
		logger.Info("Clara server stopped")
		return nil
	}
	logger.Error("HTTP server failed", "error_type", fmt.Sprintf("%T", err))
	return err
}

func keygen() error {
	var secret, web [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return err
	}
	if _, err := rand.Read(web[:]); err != nil {
		return err
	}
	fmt.Printf("WEB_SESSION_KEY=%s\n", base64.StdEncoding.EncodeToString(web[:]))
	fmt.Printf("SECRETS_CONFIG_KEY=%s\n", base64.StdEncoding.EncodeToString(secret[:]))
	return nil
}
