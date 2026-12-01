package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"clara-cloud/ent"
	"clara-cloud/internal/agent"
	"clara-cloud/internal/audit"
	"clara-cloud/internal/auth"
	"clara-cloud/internal/billing"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/calendar"
	"clara-cloud/internal/channel"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db/entstore"
	"clara-cloud/internal/device"
	"clara-cloud/internal/knowledge"
	"clara-cloud/internal/logging"
	"clara-cloud/internal/relay"
	"clara-cloud/internal/requestlog"
	"clara-cloud/internal/runtimesettings"
	"clara-cloud/internal/secret"
	"clara-cloud/internal/server"
	"clara-cloud/internal/speech"
	"clara-cloud/internal/websearch"
	"github.com/gofrs/flock"
	"github.com/samber/do/v2"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	const usage = "clara-cloud [server [--demo] | keygen | admin EMAIL | migrate-message-attachments --dry-run|--apply]"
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
	case "migrate-message-attachments":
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
	case "migrate-message-attachments":
		return migrateAttachmentMessages(ctx, databaseConfig(cfg), args)
	case "admin":
		database, err := entstore.Open(ctx, databaseConfig(cfg))
		if err != nil {
			return err
		}
		defer database.Close()
		return (auth.Service{DB: database, Config: cfg}).Promote(ctx, args[0])
	default:
		return serve(ctx, cfg, demo)
	}
}

func databaseConfig(cfg config.Env) entstore.Config {
	return entstore.Config{DataRoot: cfg.DataRoot, DatabaseURL: cfg.DatabaseURL}
}

func migrateAttachmentMessages(ctx context.Context, cfg entstore.Config, args []string) error {
	if len(args) != 1 || (args[0] != "--dry-run" && args[0] != "--apply") {
		return errors.New("usage: clara-cloud migrate-message-attachments --dry-run|--apply")
	}
	if args[0] == "--dry-run" {
		store, err := entstore.Open(ctx, cfg)
		if err != nil {
			return err
		}
		defer store.Close()
		report, err := store.InspectAttachmentMigration(ctx)
		if err == nil {
			printAttachmentMigration("dry run", report)
		}
		return err
	}
	if cfg.DataRoot == "" {
		return errors.New("DATA_ROOT is required")
	}
	lock := flock.New(filepath.Join(cfg.DataRoot, "server.lock"))
	defer lock.Close()
	locked, err := lock.TryLock()
	if err != nil {
		return err
	}
	if !locked {
		return errors.New("stop the workspace server before migrating message attachments")
	}
	store, err := entstore.InitializeServer(ctx, cfg)
	if err != nil {
		return err
	}
	defer store.Close()
	report, err := store.MigrateMessageAttachments(ctx)
	if err == nil {
		printAttachmentMigration("complete", report)
	}
	return err
}

func printAttachmentMigration(state string, report entstore.AttachmentMigrationReport) {
	fmt.Printf("%s: scanned %d messages, normalized %d messages with %d attachments, added %d message rows\n",
		state, report.Messages, report.LegacyMessages, report.Attachments, report.AddedMessages)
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
	webSearch, err := websearch.New(websearch.Config{
		Provider:        cfg.WebSearchProvider,
		OpenSERPBaseURL: cfg.WebSearchOpenSERPBaseURL,
		DeepSeekBaseURL: cfg.WebSearchDeepSeekBaseURL,
		DeepSeekAPIKey:  cfg.WebSearchDeepSeekAPIKey,
	})
	if err != nil {
		return fmt.Errorf("configure web search: %w", err)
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
	logger, flush, err := logging.New(cfg)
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
	do.Provide(injector, func(i do.Injector) (*entstore.Store, error) {
		return entstore.InitializeServer(ctx, databaseConfig(do.MustInvoke[config.Env](i)))
	})
	do.Provide(injector, func(i do.Injector) (*blob.Store, error) {
		database, err := do.Invoke[*entstore.Store](i)
		if err != nil {
			return nil, err
		}
		return blob.New(ctx, database, do.MustInvoke[config.Env](i))
	})
	do.Provide(injector, func(i do.Injector) (*device.Service, error) {
		database, err := do.Invoke[*entstore.Store](i)
		if err != nil {
			return nil, err
		}
		return device.New(database, credentials)
	})
	database, err := do.Invoke[*entstore.Store](injector)
	if err != nil {
		return err
	}
	defer database.Close()
	accountBilling := billing.Service{DB: database, Currency: cfg.BillingCurrency}
	if err := accountBilling.EnsureCurrency(ctx); err != nil {
		return err
	}
	settings, err := runtimesettings.Open(ctx, database)
	if err != nil {
		return err
	}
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
	logger.Debug("storage initialized", "blob_backend", cfg.BlobBackend)
	agents := agent.New(database, objects, devices, nil, settings.Agent().MaxConcurrentTurns, logger)
	agents.Settings = settings
	agents.WebSearch = webSearch
	agents.WebFetchEnabled = cfg.WebSearchFetchEnabled
	personalCalendar := calendar.New(database)
	if err := personalCalendar.ReindexSearch(ctx); err != nil {
		return fmt.Errorf("reindex calendar search: %w", err)
	}
	agents.Calendar = personalCalendar
	spaces := knowledge.New(database, objects)
	if err := spaces.MigrateStorage(ctx); err != nil {
		return err
	}
	if err := agents.MigrateLegacyAgentFiles(ctx); err != nil {
		return err
	}
	if err := objects.BackfillSearch(ctx); err != nil {
		return err
	}
	agents.Knowledge = spaces
	agents.AutomationSecrets = credentials
	agents.ImageReferenceSecrets = credentials
	agents.TickInterval = cfg.AgentTickInterval
	agents.SpeechRuntime = speech.NewRuntime(settings, cfg.SpeechHTTPURL, cfg.SpeechWSURL)
	defer agents.SpeechRuntime.Close()
	channels, err := channel.New(database, objects, agents.Clara, cfg, logger)
	if err != nil {
		return err
	}
	if err := channels.Prepare(ctx); err != nil {
		return fmt.Errorf("prepare chat channels: %w", err)
	}
	agents.ChannelTyping = channels.TrackTyping
	agents.AwaitChannelDelivery = channels.AwaitDelivery
	authentication := auth.Service{DB: database, Config: cfg, Settings: settings}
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
	agents.RelayBilling = true
	if demo {
		agents.Model = agent.Demo{}
	} else {
		agents.ResolveModel = relays.AgentModel
	}
	if err := agents.RecoverContextOperations(ctx); err != nil {
		return err
	}
	if err := agents.RecoverStoppingTurns(ctx); err != nil {
		return err
	}
	if err := agents.PruneTemporaryConversations(ctx); err != nil {
		return err
	}
	logger.Debug("services initialized", "model_demo", demo,
		"oidc_enabled", cfg.OIDCProviders != "", "speech_enabled", agents.SpeechClient().Enabled(), "max_concurrent_turns", settings.Agent().MaxConcurrentTurns)
	app := &server.Server{
		Relay: relays, OIDC: oidc, Passkeys: passkeys, EmailChanges: emailChanges,
		Channels: channels, Agents: agents, Auth: authentication, Blobs: objects, Calendar: personalCalendar,
		Devices: devices, Knowledge: spaces, Log: logger,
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
	startWorker("agent", agents.Run)
	startWorker("automation", agents.RunAutomations)
	startWorker("automation_imap", agents.RunAutomationIMAP)
	startWorker("agent_tick", agents.RunAgentTicks)
	startWorker("channel", channels.Run)
	startWorker("knowledge_search", func(runCtx context.Context) {
		const batchSize = 50
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for runCtx.Err() == nil {
			repaired, err := spaces.RepairSearchIndex(runCtx, batchSize)
			if err != nil && runCtx.Err() == nil {
				logger.Warn("knowledge search repair failed", "error_type", fmt.Sprintf("%T", err))
			}
			if err == nil && repaired == batchSize {
				continue
			}
			select {
			case <-ticker.C:
			case <-runCtx.Done():
				return
			}
		}
	})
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
				if err := emailChanges.DeliverNotifications(entstore.WithoutDebugLogging(runCtx)); err != nil && runCtx.Err() == nil {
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
			if err := spaces.PurgeExpired(runCtx, started); err != nil && runCtx.Err() == nil {
				logger.Warn("knowledge trash cleanup failed", "error_type", fmt.Sprintf("%T", err))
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
				if err := agents.PruneTemporaryConversations(runCtx); err != nil && runCtx.Err() == nil {
					logger.Warn("temporary conversation cleanup failed", "error_type", fmt.Sprintf("%T", err))
				}
			case <-runCtx.Done():
				return
			}
		}
	})
	httpServer := &http.Server{
		Addr:              cfg.Listen,
		Handler:           handler,
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelError),
		BaseContext:       func(net.Listener) context.Context { return runCtx },
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       90 * time.Second,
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
