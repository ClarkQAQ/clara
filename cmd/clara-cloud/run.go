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
	"maps"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	ent "clara/ent/cloud"
	"clara/internal/config"
	"clara/internal/logging"
	"clara/internal/secret"
	"clara/internal/selected/account/cloud"
	"clara/internal/selected/account/cloud/authzen"
	"clara/internal/selected/audit/cloud"
	"clara/internal/selected/billing/cloud"
	"clara/internal/selected/channels/cloud"
	"clara/internal/selected/channels/cloud/tools"
	"clara/internal/selected/chat/cloud/host"
	"clara/internal/selected/chat/cloud/services"
	"clara/internal/selected/containers/cloud"
	"clara/internal/selected/devices/cloud"
	"clara/internal/selected/knowledge/cloud"
	"clara/internal/selected/models/cloud"
	"clara/internal/selected/observability/cloud"
	"clara/internal/selected/settings/cloud"
	"clara/internal/selected/storage/cloud"
	"clara/internal/server"
	store "clara/internal/store/cloud"
	"github.com/gofrs/flock"
	"github.com/samber/do/v2"
)

type maintenanceTask func(context.Context, do.Injector, time.Time) error

type agentInstaller func(do.Injector, bool) error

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
		i := do.New()
		do.ProvideValue(i, cfg)
		do.Provide(i, func(i do.Injector) (*store.Store, error) {
			return store.Open(ctx, databaseConfig(do.MustInvoke[config.Env](i)))
		})
		do.Provide(i, func(i do.Injector) (auth.Service, error) {
			return auth.Service{DB: do.MustInvoke[*store.Store](i), Config: do.MustInvoke[config.Env](i)}, nil
		})
		database, err := do.Invoke[*store.Store](i)
		if err != nil {
			return err
		}
		defer database.Close()
		admin, err := do.Invoke[auth.Service](i)
		if err != nil {
			return err
		}
		return admin.Promote(ctx, args[0])
	default:
		return serve(ctx, cfg, demo)
	}
}

func databaseConfig(cfg config.Env) store.Config {
	return store.Config{DataRoot: cfg.DataRoot, DatabaseURL: cfg.DatabaseURL}
}

type bodyTimeoutPolicy func(*http.Request, time.Duration) time.Duration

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
			timeout := settings.Limits().HTTPTimeout
			if bodyTimeout != nil {
				timeout = bodyTimeout(r, timeout)
			}
			r.Body = &idleBody{r.Body, http.NewResponseController(w), timeout}
		}
		next.ServeHTTP(w, r)
	})
}

func registerCloudServices(ctx context.Context, i do.Injector, cfg config.Env, credentials *secret.Box, logger *slog.Logger) {
	do.ProvideValue(i, cfg)
	do.ProvideValue(i, logger)
	do.ProvideValue(i, credentials)
	do.Provide(i, func(i do.Injector) (*store.Store, error) {
		return store.InitializeServer(ctx, databaseConfig(do.MustInvoke[config.Env](i)))
	})
	do.Provide(i, func(i do.Injector) (*blob.Store, error) {
		return blob.New(ctx, do.MustInvoke[*store.Store](i), do.MustInvoke[config.Env](i))
	})
	do.Provide(i, func(i do.Injector) (*device.Service, error) {
		return device.New(do.MustInvoke[*store.Store](i), do.MustInvoke[*secret.Box](i))
	})
	container.Register(ctx, i, filepath.Join(cfg.DataRoot, "containers"))
	do.Provide(i, do.InvokeStruct[*host.Storage])
	do.Provide(i, do.InvokeStruct[*host.Channels])
	do.Provide(i, do.InvokeStruct[*host.AutomationKeys])
	do.Provide(i, do.InvokeStruct[*host.ImageKeys])
	do.Provide(i, func(i do.Injector) (*toolchannel.Service, error) {
		return &toolchannel.Service{Wallet: *do.MustInvoke[*billing.Service](i), Secrets: credentials, Settings: do.MustInvoke[*runtimesettings.Store](i)}, nil
	})
	do.Provide(i, func(i do.Injector) (*knowledge.Service, error) {
		return knowledge.New(do.MustInvoke[*store.Store](i), do.MustInvoke[*blob.Store](i)), nil
	})
	do.Provide(i, func(i do.Injector) (*channel.Service, error) {
		return channel.New(do.MustInvoke[*store.Store](i), do.MustInvoke[*blob.Store](i), do.MustInvoke[*services.Services](i).Conversations, cfg, logger)
	})
	do.Provide(i, do.InvokeStruct[auth.Service])
	do.Provide(i, func(i do.Injector) (*auth.OIDC, error) { return auth.NewOIDC(do.MustInvoke[auth.Service](i), cfg) })
	do.Provide(i, func(i do.Injector) (*auth.Passkeys, error) {
		return auth.NewPasskeys(do.MustInvoke[auth.Service](i), cfg, credentials)
	})
	do.Provide(i, func(i do.Injector) (*auth.EmailChanges, error) {
		return auth.NewEmailChanges(do.MustInvoke[auth.Service](i), cfg)
	})
	do.Provide(i, func(i do.Injector) (*relay.Service, error) {
		return relay.New(do.MustInvoke[*store.Store](i), do.MustInvoke[auth.Service](i), cfg, logger)
	})
	do.Provide(i, func(i do.Injector) (requestlog.Store, error) {
		return requestlog.New(do.MustInvoke[*store.Store](i)), nil
	})
	do.Provide(i, do.InvokeStruct[server.Context])
	do.Provide(i, server.NewServer)
	server.RegisterModules(i)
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
	i := do.New(services.Register)
	registerCloudServices(ctx, i, cfg, credentials, logger)
	database, err := do.Invoke[*store.Store](i)
	if err != nil {
		return err
	}
	defer database.Close()
	accountBilling := billing.Service{DB: database, Secrets: credentials, Currency: cfg.BillingCurrency, Debug: cfg.PaymentDebugEnabled}
	if err := accountBilling.EnsureCurrency(ctx); err != nil {
		return err
	}
	settings, err := runtimesettings.Open(ctx, database)
	if err != nil {
		return err
	}
	liveSettings.Store(settings)
	accountBilling.Settings = settings
	do.ProvideValue(i, settings)
	do.ProvideValue(i, &accountBilling)
	do.ProvideValue(i, &host.Policy{Settings: settings, MaxTurns: settings.Agent().MaxConcurrentTurns})

	objects, err := do.Invoke[*blob.Store](i)
	if err != nil {
		return err
	}
	defer objects.Close()
	objects.UseRuntimeSettings(settings)
	devices, err := do.Invoke[*device.Service](i)
	if err != nil {
		return err
	}
	containers, err := do.Invoke[*container.Service](i)
	if err != nil {
		return err
	}
	defer containers.Close()
	devices.Settings = settings
	devices.Containers = containers
	devices.SetSSHEnabled(settings.Account().SSHEnabled)
	defer devices.SetSSHEnabled(false)
	logger.Debug("storage initialized", "blob_backend", cfg.BlobBackend)

	if enableAgent != nil {
		if err := enableAgent(i, demo); err != nil {
			return err
		}
	}
	agents, err := do.Invoke[*services.Services](i)
	if err != nil {
		return err
	}
	channels, err := do.Invoke[*channel.Service](i)
	if err != nil {
		return err
	}
	if err := channels.Prepare(ctx); err != nil {
		return fmt.Errorf("prepare chat channels: %w", err)
	}
	agents.ChannelTyping, agents.AwaitChannelDelivery = channels.TrackTyping, channels.AwaitDelivery
	admission, err := authzen.New(ctx, cfg, settings)
	if err != nil {
		return err
	}
	defer admission.Close()
	do.ProvideValue(i, admission)
	app, err := do.Invoke[*server.Server](i)
	if err != nil {
		return err
	}
	relays, err := do.Invoke[*relay.Service](i)
	if err != nil {
		return err
	}
	defer relays.Close()
	relays.ModelDemo = demo
	app.Relay = relays
	logs, err := do.Invoke[requestlog.Store](i)
	if err != nil {
		return err
	}
	agents.ListModels = relays.Models
	agents.SelectModel = relays.SelectModel
	if !demo {
		agents.ResolveModel = relays.AgentModel
	}
	if err := logs.Recover(ctx); err != nil {
		return err
	}
	if err := agents.Context.Recover(ctx); err != nil {
		return err
	}
	if agents.Workers != nil {
		if err := agents.Scheduler.RecoverStoppingTurns(ctx); err != nil {
			return err
		}
	} else {
		agents.Conversations.ExecutionUnavailable = true
	}
	if err := agents.Conversations.PruneTemporaryConversations(ctx); err != nil {
		return err
	}
	logger.Debug("services initialized", "model_demo", demo,
		"oidc_enabled", cfg.OIDCProviders != "", "max_concurrent_turns", settings.Agent().MaxConcurrentTurns)
	handler := app.Handler(cfg)
	listener, err := new(net.ListenConfig).Listen(ctx, "tcp", cfg.Listen)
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
	if agents.Workers != nil {
		startWorker("agent", agents.Workers.Run)
		startWorker("automation", agents.Automation.Run)
		startWorker("automation_imap", agents.Automation.RunIMAP)
		startWorker("agent_tick", agents.Ticks.Run)
	}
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
	if emailChanges := app.EmailChanges; emailChanges != nil {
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
			if err := app.Auth.PruneCredentials(runCtx, started); err != nil && runCtx.Err() == nil {
				logger.Warn("session and login grant cleanup failed", "error_type", fmt.Sprintf("%T", err))
			}
			if err := database.Write(runCtx, func(tx *ent.Tx) error { return logs.Prune(runCtx, tx) }); err != nil && runCtx.Err() == nil {
				logger.Warn("request log cleanup failed", "error_type", fmt.Sprintf("%T", err))
			}
			for _, key := range slices.Sorted(maps.Keys(maintenanceTasks)) {
				if runCtx.Err() != nil {
					return
				}
				if err := maintenanceTasks[key](runCtx, i, started); err != nil && runCtx.Err() == nil {
					logger.Warn("module maintenance failed", "module", key, "error_type", fmt.Sprintf("%T", err))
				}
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
