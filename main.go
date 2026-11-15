package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"clara-cloud/internal/agent"
	"clara-cloud/internal/audit"
	"clara-cloud/internal/auth"
	"clara-cloud/internal/blob"
	"clara-cloud/internal/channel"
	"clara-cloud/internal/config"
	"clara-cloud/internal/db"
	"clara-cloud/internal/device"
	"clara-cloud/internal/logging"
	"clara-cloud/internal/relay"
	"clara-cloud/internal/requestlog"
	"clara-cloud/internal/secret"
	"clara-cloud/internal/server"
	"clara-cloud/internal/speech"
	"clara-code/pkg/model"
	"github.com/gofrs/flock"
	"github.com/samber/do/v2"
	"golang.org/x/crypto/ssh"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 1 && args[0] == "keygen" {
		return keygen()
	}
	if len(args) > 0 && (args[0] == "help" || args[0] == "--help") {
		fmt.Println("Usage: clara-cloud [server | keygen | admin EMAIL]")
		fmt.Println("  admin EMAIL  Grant administrator access to an existing account.")
		return nil
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if len(args) == 2 && args[0] == "admin" {
		database, err := db.Open(ctx, cfg.DataRoot)
		if err != nil {
			return err
		}
		defer database.Close()
		return (auth.Service{DB: database, Config: cfg}).Promote(ctx, args[1])
	}
	if len(args) > 1 || (len(args) == 1 && args[0] != "server") {
		return errors.New("usage: clara-cloud [server | keygen | admin EMAIL]")
	}
	return serve(ctx, cfg)
}

func serve(ctx context.Context, cfg config.Env) error {
	credentials, err := secret.New(cfg.SecretsConfigKey)
	if err != nil {
		return err
	}
	if credentials == nil {
		return errors.New("SECRETS_CONFIG_KEY is required to start the server")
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
		return errors.New("another Clara Cloud server owns this data directory")
	}
	defer lock.Close()
	logger, flush, err := logging.New(cfg.StdLogLevel, cfg.LogFile)
	if err != nil {
		return err
	}
	defer flush()
	injector := do.New()
	do.ProvideValue(injector, cfg)
	do.Provide(injector, func(i do.Injector) (*db.Store, error) {
		return db.Open(ctx, do.MustInvoke[config.Env](i).DataRoot)
	})
	do.Provide(injector, func(i do.Injector) (*blob.Store, error) {
		database, err := do.Invoke[*db.Store](i)
		if err != nil {
			return nil, err
		}
		return blob.New(ctx, database, do.MustInvoke[config.Env](i))
	})
	do.Provide(injector, func(i do.Injector) (*device.Service, error) {
		database, err := do.Invoke[*db.Store](i)
		if err != nil {
			return nil, err
		}
		return device.New(database, do.MustInvoke[config.Env](i).SSHPrivateKey)
	})
	database, err := do.Invoke[*db.Store](injector)
	if err != nil {
		return err
	}
	defer database.Close()
	objects, err := do.Invoke[*blob.Store](injector)
	if err != nil {
		return err
	}
	devices, err := do.Invoke[*device.Service](injector)
	if err != nil {
		return err
	}
	language, err := openModel(cfg)
	if err != nil {
		return err
	}
	agents := agent.New(database, objects, devices, language, cfg.MaxConcurrentTurns, logger)
	agents.AutomationSecrets = credentials
	agents.QuotaTokensPerMonth = cfg.QuotaTokensPerMonth
	agents.QuotaConcurrentTurns = cfg.QuotaConcurrentTurns
	agents.Speech = speech.New(cfg)
	channels, err := channel.New(database, objects, agents.Clara, cfg, logger)
	if err != nil {
		return err
	}
	authentication := auth.Service{DB: database, Config: cfg}
	oidc, err := auth.NewOIDC(authentication, cfg)
	if err != nil {
		return err
	}
	relays, err := relay.New(database, authentication, cfg, logger)
	if err != nil {
		return err
	}
	logs := requestlog.New(database)
	if err := logs.Recover(ctx); err != nil {
		return err
	}
	agents.ListModels = relays.Models
	agents.SelectModel = relays.SelectModel
	if !cfg.ModelDemo {
		agents.ResolveModel = relays.AgentModel
	}
	if err := agents.RecoverContextOperations(ctx); err != nil {
		return err
	}
	if err := agents.PruneTemporaryConversations(ctx); err != nil {
		return err
	}
	app := &server.Server{Relay: relays, OIDC: oidc, Channels: channels, Agents: agents, Auth: authentication, Blobs: objects, Devices: devices, Log: logger}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		agents.Run(runCtx)
	}()
	var integrations sync.WaitGroup
	integrations.Go(func() { agents.RunAutomations(runCtx) })
	integrations.Go(func() { agents.RunAutomationIMAP(runCtx) })
	integrations.Go(func() { channels.Run(runCtx) })
	gcDone := make(chan struct{})
	go func() {
		defer close(gcDone)
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			if err := objects.PurgeExpiredTrash(runCtx, time.Now()); err != nil && runCtx.Err() == nil {
				logger.Warn("trash cleanup failed", "error_type", fmt.Sprintf("%T", err))
			}
			if err := objects.CleanUnreferenced(runCtx, time.Now().Add(-cfg.BlobGrace)); err != nil && runCtx.Err() == nil {
				logger.Warn("blob cleanup failed", "error_type", fmt.Sprintf("%T", err))
			}
			_, _ = database.ExecContext(runCtx, "DELETE FROM sessions WHERE expires_at<=?", time.Now().UnixMilli())
			_, _ = database.ExecContext(runCtx, "DELETE FROM login_grants WHERE expires_at<=?", time.Now().UnixMilli())
			if err := logs.DB.Transaction(runCtx, func(tx *sql.Tx) error { return requestlog.Prune(runCtx, tx) }); err != nil && runCtx.Err() == nil {
				logger.Warn("request log cleanup failed")
			}
			if err := audit.Prune(runCtx, database); err != nil && runCtx.Err() == nil {
				logger.Warn("audit cleanup failed")
			}
			select {
			case <-ticker.C:
				if err := agents.PruneTemporaryConversations(runCtx); err != nil && runCtx.Err() == nil {
					logger.Warn("temporary conversation cleanup failed")
				}
			case <-runCtx.Done():
				return
			}
		}
	}()
	defer func() { cancel(); <-done; <-gcDone; integrations.Wait() }()
	httpServer := &http.Server{Addr: cfg.Listen, Handler: app.Handler(cfg), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 60 * time.Second, IdleTimeout: 90 * time.Second}
	httpServer.RegisterOnShutdown(cancel)
	stopServer := context.AfterFunc(runCtx, func() {
		shutdown, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if err := httpServer.Shutdown(shutdown); err != nil {
			_ = httpServer.Close()
		}
	})
	defer stopServer()
	logger.Info("Clara Cloud listening", "address", cfg.Listen)
	err = httpServer.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func openModel(cfg config.Env) (model.LanguageModel, error) {
	if cfg.ModelDemo {
		return agent.Demo{}, nil
	}
	if cfg.ModelEndpoint == "" && cfg.Model == "" {
		return nil, nil
	}
	if cfg.ModelEndpoint == "" || cfg.Model == "" {
		return nil, errors.New("MODEL_ENDPOINT and MODEL must be configured together")
	}
	if cfg.ModelProtocol != "responses" && cfg.ModelProtocol != "completions" {
		return nil, errors.New("MODEL_PROTOCOL must be responses or completions")
	}
	return nil, nil
}

func keygen() error {
	var secret, web [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return err
	}
	if _, err := rand.Read(web[:]); err != nil {
		return err
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	block, err := ssh.MarshalPrivateKey(key, "clara-cloud")
	if err != nil {
		return err
	}
	fmt.Printf("WEB_SESSION_KEY=%s\n", base64.StdEncoding.EncodeToString(web[:]))
	fmt.Printf("SECRETS_CONFIG_KEY=%s\n", base64.StdEncoding.EncodeToString(secret[:]))
	fmt.Printf("SECRETS_SSH_PRIVATE_KEY=%s\n", base64.StdEncoding.EncodeToString(pem.EncodeToMemory(block)))
	return nil
}
