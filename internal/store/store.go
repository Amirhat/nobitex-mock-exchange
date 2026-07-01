// Package store wires the persistence + cache factories, applying the graceful
// in-memory fallback: if the configured backend is disabled or unreachable, an
// in-memory implementation is used so the service always boots.
package store

import (
	"context"
	"database/sql"

	"nobitex-exchange/internal/cache"
	cachemem "nobitex-exchange/internal/cache/memory"
	"nobitex-exchange/internal/cache/dragonfly"
	"nobitex-exchange/internal/config"
	"nobitex-exchange/internal/repos"
	"nobitex-exchange/internal/repos/memory"
	"nobitex-exchange/internal/repos/tidb"
	"nobitex-exchange/migrations"

	"github.com/pressly/goose/v3"
	"go.uber.org/zap"
)

// OpenStore returns a TiDB-backed store (migrations applied) when reachable,
// otherwise an in-memory store.
func OpenStore(ctx context.Context, cfg *config.Config, logger *zap.Logger) repos.Store {
	if !cfg.Database.Enabled {
		logger.Info("store: in-memory (database disabled in config)")
		return memory.New()
	}
	db, err := tidb.Open(ctx, cfg.Database)
	if err != nil {
		logger.Warn("store: TiDB unreachable, falling back to in-memory", zap.Error(err))
		return memory.New()
	}
	if err := Migrate(db); err != nil {
		logger.Warn("store: migration failed, falling back to in-memory", zap.Error(err))
		_ = db.Close()
		return memory.New()
	}
	logger.Info("store: TiDB", zap.String("host", cfg.Database.Host), zap.Int("port", cfg.Database.Port))
	return tidb.NewStore(db)
}

// Migrate applies the embedded goose migrations to db.
func Migrate(db *sql.DB) error {
	goose.SetBaseFS(migrations.FS)
	if err := goose.SetDialect("mysql"); err != nil {
		return err
	}
	goose.SetLogger(goose.NopLogger())
	return goose.Up(db, migrations.Dir)
}

// OpenCache returns a Dragonfly-backed cache when reachable, otherwise memory.
func OpenCache(ctx context.Context, cfg *config.Config, logger *zap.Logger) cache.Cache {
	if !cfg.Cache.Enabled {
		logger.Info("cache: in-memory (cache disabled in config)")
		return cachemem.New()
	}
	c, err := dragonfly.New(ctx, cfg.Cache)
	if err != nil {
		logger.Warn("cache: Dragonfly unreachable, falling back to in-memory", zap.Error(err))
		return cachemem.New()
	}
	logger.Info("cache: Dragonfly", zap.String("addr", cfg.Cache.Addr))
	return c
}
