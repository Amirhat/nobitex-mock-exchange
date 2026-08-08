// Command mock runs the nobitex-exchange mock with a CSV-driven price feed:
// the exact cmd/server API surface (HTTP, WebSocket, auth, trading engine,
// error shapes) with every external dependency replaced in-process — no TiDB,
// no DragonflyDB, no NATS. Orderbooks and trades come from CSV scenario files
// replayed on a loop (format and catalog: docs/mock-guide.md).
//
// Keep the wiring below in lockstep with cmd/server/main.go: the fidelity
// contract is that a client cannot tell the two apart except for where prices
// come from.
package main

import (
	"context"
	"flag"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"nobitex-exchange/internal/auth"
	cachemem "nobitex-exchange/internal/cache/memory"
	"nobitex-exchange/internal/config"
	"nobitex-exchange/internal/feed"
	"nobitex-exchange/internal/marketdata"
	"nobitex-exchange/internal/monitoring"
	"nobitex-exchange/internal/replay"
	"nobitex-exchange/internal/repos/memory"
	"nobitex-exchange/internal/testctl"
	"nobitex-exchange/internal/trading"
	"nobitex-exchange/internal/transport/http/handler/apikeys"
	"nobitex-exchange/internal/transport/http/handler/health"
	"nobitex-exchange/internal/transport/http/handler/internaladmin"
	"nobitex-exchange/internal/transport/http/handler/market"
	"nobitex-exchange/internal/transport/http/handler/orders"
	"nobitex-exchange/internal/transport/http/handler/swagger"
	testctlhandler "nobitex-exchange/internal/transport/http/handler/testctl"
	"nobitex-exchange/internal/transport/http/handler/users"
	"nobitex-exchange/internal/transport/http/middleware"
	"nobitex-exchange/internal/transport/http/server"
	"nobitex-exchange/internal/ws"

	"github.com/gofiber/fiber/v3"
	"go.uber.org/zap"
)

const defaultScenariosFolder = "./scenarios/default"

func main() {
	var (
		configFolder    = flag.String("config-folder", "./config", "folder containing the config file")
		configName      = flag.String("config-name", "config", "config file name (without extension)")
		configPath      = flag.String("config", "", "full path to a config yaml (overrides --config-folder/--config-name; also read from CONFIG_PATH)")
		scenariosFolder = flag.String("scenarios-folder", "", "folder of CSV scenario files (also read from NOBITEX_SCENARIOS_FOLDER; default "+defaultScenariosFolder+")")
	)
	flag.Parse()

	folder, name := *configFolder, *configName
	if path := firstNonEmpty(*configPath, os.Getenv("CONFIG_PATH")); path != "" {
		folder = filepath.Dir(path)
		name = strings.TrimSuffix(strings.TrimSuffix(filepath.Base(path), ".yaml"), ".yml")
	}
	scenariosDir := firstNonEmpty(*scenariosFolder, os.Getenv("NOBITEX_SCENARIOS_FOLDER"), defaultScenariosFolder)

	cfg, err := config.Load(folder, name)
	if err != nil {
		panic("load config: " + err.Error())
	}

	logger, err := monitoring.NewLogger(cfg.Log)
	if err != nil {
		panic("build logger: " + err.Error())
	}
	defer func() { _ = logger.Sync() }()

	logger.Info("starting nobitex-exchange (mock: CSV feed, in-memory backends)",
		zap.String("addr", cfg.Server.Addr()), zap.String("scenarios", scenariosDir))
	logger.Info("mock: database/cache/nats config is ignored — in-memory store and cache, CSV-replay feed")

	// Validate the whole scenario folder before serving any traffic.
	scenarios, err := replay.LoadFolder(scenariosDir)
	if err != nil {
		logger.Error("invalid scenarios", zap.Error(err))
		_ = logger.Sync()
		os.Exit(1)
	}
	for _, sc := range scenarios {
		logger.Info("scenario loaded", zap.String("file", sc.File), zap.String("market", sc.Market.Dash()),
			zap.Int("events", len(sc.Events)), zap.Int64("loop_ms", sc.DurationMs))
	}

	// Signal-aware root context for graceful shutdown.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Persistence + cache: always in-memory — the mock never dials out.
	repoStore := memory.New()
	defer func() { _ = repoStore.Close() }()
	kv := cachemem.New()
	defer func() { _ = kv.Close() }()
	_ = kv // reserved for hot-path caching (parity with cmd/server)

	// Market-data feed: CSV replay -> in-memory market store, through the same
	// decode path the NATS feed uses. Subscriptions are registered first so the
	// t=0 events of the first loop are delivered. The broker deliberately does
	// NOT use the signal context: like the NATS broker in cmd/server (closed by
	// a defer, after the HTTP drain and sweeper wait), the feed must keep
	// delivering through graceful shutdown so drained requests never see a
	// frozen book.
	mdStore := marketdata.New()
	broker := replay.NewBroker(scenarios, cfg.NATS, logger)
	defer broker.Close()
	mdFeed := feed.New(broker, mdStore, cfg.NATS, logger)
	if err := mdFeed.Start(); err != nil {
		logger.Error("failed to start market feed", zap.Error(err))
	}
	broker.Start(context.Background())

	// Trading engine + resting-order sweeper. The returned channel closes once
	// the sweeper has fully stopped; main waits on it before the store closes.
	// Test-control plane. `directives` is nil unless ENABLE_TEST_CONTROL is set,
	// in which case nothing below can be armed and no /_test route is mounted.
	directives := testctl.New()
	tradingSvc := trading.NewWithDirectives(repoStore, mdStore, cfg, logger, directives)
	sweeperDone := tradingSvc.StartSweeper(ctx)

	// Best-effort Centrifugo-style WebSocket (separate port, same bind host).
	if cfg.WS.Enabled {
		ws.New(mdStore, cfg.WS.Addr(cfg.Server.Host), logger).Start(ctx)
	}

	// HTTP server + routes.
	srv := server.New(cfg, logger)
	authMw := middleware.Auth(repoStore, cfg.Auth)

	health.New().Register(srv.App)
	swagger.New("api/openapi/swagger.yaml").Register(srv.App)
	market.New(mdStore).Register(srv.App)
	internaladmin.New(repoStore).Register(srv.App)
	apikeys.New(repoStore).Register(srv.App, authMw)
	users.New(repoStore).Register(srv.App, authMw)
	orders.New(tradingSvc).Register(srv.App, authMw)
	testctlhandler.New(directives).Register(srv.App)

	// WebSocket auth token (authenticated), consumed before opening a WS
	// channel. Envelope includes status:"ok" — routexec's (currently disabled)
	// ws-token fetcher requires it.
	srv.App.Get("/auth/ws/token/", authMw, func(c fiber.Ctx) error {
		token, err := auth.GenerateToken()
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"status": "failed", "code": "InternalError"})
		}
		return c.JSON(fiber.Map{"status": "ok", "token": token})
	})

	srv.RegisterNotFound()

	go func() {
		if err := srv.Start(); err != nil {
			logger.Error("http server stopped", zap.Error(err))
			stop()
		}
	}()

	<-ctx.Done()
	logger.Info("shutting down…")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed", zap.Error(err))
	}

	// Wait for any in-flight sweeper pass to finish before the deferred
	// broker/cache/store closes run — a settlement must never lose its second
	// leg to a closing store.
	select {
	case <-sweeperDone:
	case <-time.After(20 * time.Second):
		logger.Error("sweeper did not stop in time")
	}
	logger.Info("stopped")
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
