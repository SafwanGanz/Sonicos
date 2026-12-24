package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/SafwanGanz/Sonicos/internal/api"
	"github.com/SafwanGanz/Sonicos/internal/commands"
	"github.com/SafwanGanz/Sonicos/internal/config"
	"github.com/SafwanGanz/Sonicos/internal/functions/ai"
	"github.com/SafwanGanz/Sonicos/internal/functions/moderation"
	"github.com/SafwanGanz/Sonicos/internal/functions/privacy"
	"github.com/SafwanGanz/Sonicos/internal/observability"
	"github.com/SafwanGanz/Sonicos/internal/observability/audit"
	"github.com/SafwanGanz/Sonicos/internal/owner"
	_ "github.com/SafwanGanz/Sonicos/internal/plugins"
	"github.com/SafwanGanz/Sonicos/internal/queue"
	"github.com/SafwanGanz/Sonicos/internal/streaming"
	"github.com/SafwanGanz/Sonicos/internal/whatsapp"
	"github.com/polymorfa/hypermeow/store/sqlstore"
)

// App holds the fully-wired application dependencies.
type App struct {
	cfg      config.Config
	logger   *slog.Logger
	audit    *audit.Logger
	registry *command.Registry
	db       *sql.DB
	store    *sqlstore.Container
	queue    *queue.Queue
	modStore *moderation.SQLStore
	bot      *whatsapp.Bot
	server   *http.Server
}

// Bootstrap loads configuration, opens storage, and constructs every component.
// It does not start any long-running work.
func Bootstrap(ctx context.Context) (*App, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}

	logger := observability.NewLogger(cfg.LogLevel)
	slog.SetDefault(logger)

	owner.Set(cfg.OwnerJIDs)
	owner.SetEnvSudo(cfg.SudoNumbers)
	owner.SetMode(cfg.BotMode)
	command.SetCurrentPrefix(cfg.Prefix)
	auditLog := audit.New(logger, 1000)

	registry, err := command.Default()
	if err != nil {
		return nil, err
	}

	store, db, err := whatsapp.OpenStoreWithDB(ctx, cfg.DatabaseDriver, cfg.DatabaseURL)
	if err != nil {
		return nil, err
	}

	deduper := queue.NewMemory()
	processor, err := command.NewProcessor(registry, deduper, cfg.Prefix, cfg.CommandTimeout, logger)
	if err != nil {
		_ = store.Close()
		_ = db.Close()
		return nil, err
	}
	processor.SetPrefixFunc(command.CurrentPrefix)

	bot, err := whatsapp.NewBot(store, processor, cfg.Workers, cfg.QueueSize, logger, cfg.AutoApproveRequests, cfg.BlockedNumbers)
	if err != nil {
		_ = store.Close()
		_ = db.Close()
		return nil, err
	}
	if cfg.DatabaseDriver == "pgx" {
		bot.EnableFastStore(ctx, db)
	}

	q, err := queue.New(ctx, db, cfg.DatabaseDriver, logger)
	if err != nil {
		_ = store.Close()
		_ = db.Close()
		return nil, err
	}
	bot.SetMessageQueue(q)

	modStore, err := moderation.NewSQLStore(ctx, db, cfg.DatabaseDriver)
	if err != nil {
		_ = store.Close()
		_ = db.Close()
		return nil, err
	}
	bot.SetModerationStore(modStore)
	if rawMode, ok, err := modStore.GetBotSetting(ctx, "bot_mode"); err != nil {
		logger.Warn("load persisted bot mode failed", "error", err)
	} else if ok {
		owner.SetMode(rawMode)
	}
	if rawSudos, ok, err := modStore.GetBotSetting(ctx, "sudo_numbers"); err != nil {
		logger.Warn("load persisted sudo numbers failed", "error", err)
	} else if ok && rawSudos != "" {
		var list []string
		if err := json.Unmarshal([]byte(rawSudos), &list); err != nil {
			logger.Warn("decode persisted sudo numbers failed", "error", err)
		} else {
			owner.SetDynamicSudo(list)
		}
	}
	if rawPrefix, ok, err := modStore.GetBotSetting(ctx, "bot_prefix"); err != nil {
		logger.Warn("load persisted bot prefix failed", "error", err)
	} else if ok {
		command.SetCurrentPrefix(rawPrefix)
	}
	logger.Info("access control initialized", "mode", owner.Mode(), "prefix", command.CurrentPrefix(), "owners", len(owner.List()), "sudo", len(owner.SudoList()))
	ai.Configure(cfg)
	ai.LoadFromStore(ctx, modStore)
	privacy.LoadFromStore(ctx, modStore)
	streaming.SetClient(bot.CallClient())
	streaming.SetCallUnmuter(bot.UnmuteCall)

	app := &App{
		cfg:      cfg,
		logger:   logger,
		audit:    auditLog,
		registry: registry,
		db:       db,
		store:    store,
		queue:    q,
		modStore: modStore,
		bot:      bot,
	}

	app.server = app.buildServer()
	return app, nil
}

func (a *App) buildServer() *http.Server {
	cfg := a.cfg
	modBackend := cfg.DatabaseDriver
	persistent := !cfg.CloudEphemeral

	switch {
	case cfg.DashboardPassword != "":
		apiServer := api.NewServer(a.bot, a.registry, a.modStore, a.audit, cfg.DashboardPassword, cfg.CORSAllowedOrigins, a.logger)
		apiServer.SetStorageInfo(cfg.DatabaseDriver, modBackend, persistent, cfg.CloudPlatform)
		apiServer.SetWelcomeService(a.bot.WelcomeService())
		a.bot.SetEventListener(apiServer.HandleBotEvent)
		a.audit.Record("system", "info", "system", "web-dashboard", "dashboard_started", "success", "", "web onboarding dashboard enabled", map[string]any{"port": cfg.Port})
		return a.newServer(apiServer.Handler())
	case cfg.PortExplicit:
		a.logger.Warn("web dashboard disabled (DASHBOARD_PASSWORD not set); binding PORT with locked health server",
			"port", cfg.Port,
			"fix", "set DASHBOARD_PASSWORD in Railway environment variables and redeploy to restore the web console",
		)
		a.audit.Record("system", "warning", "system", "web-dashboard", "dashboard_disabled_cloud_port", "success", "", "DASHBOARD_PASSWORD empty; locked health endpoint bound on PORT", map[string]any{"port": cfg.Port})
		return a.newServer(api.NewDisabledHandler(a.audit))
	default:
		a.logger.Warn("web dashboard disabled (DASHBOARD_PASSWORD not set); binding PORT with locked health server",
			"port", cfg.Port,
			"fix", "set DASHBOARD_PASSWORD to enable the web console",
		)
		a.audit.Record("system", "warning", "system", "web-dashboard", "dashboard_disabled", "success", "", "DASHBOARD_PASSWORD empty; locked health endpoint bound on PORT", map[string]any{"port": cfg.Port})
		return a.newServer(api.NewDisabledHandler(a.audit))
	}
}

// newServer builds the production HTTP server bound to the configured PORT
// (Railway's dynamic PORT or 8080). WriteTimeout is intentionally omitted so
// long-lived Server-Sent Events (/events) are not cut off.
func (a *App) newServer(handler http.Handler) *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/ready", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if a.db == nil || a.db.PingContext(r.Context()) != nil {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ready"))
	})
	mux.Handle("/", handler)

	return &http.Server{
		Addr:              ":" + a.cfg.Port,
		Handler:           mux,
		ReadTimeout:       15 * time.Second,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}
