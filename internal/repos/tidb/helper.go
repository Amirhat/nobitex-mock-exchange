// Package tidb is the TiDB (MySQL wire) implementation of repos.Store, mirroring
// the house data-access pattern from market-data-collector
// (database/sql + go-sql-driver/mysql). Monetary values are stored as compact
// decimal strings (VARCHAR) to preserve Nobitex's exact wire formatting.
package tidb

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"nobitex-exchange/internal/config"

	_ "github.com/go-sql-driver/mysql"
)

// Open connects to TiDB, creating the schema database if necessary, and verifies
// reachability with a ping. Returns an error so callers can fall back to memory.
func Open(ctx context.Context, cfg config.DatabaseConfig) (*sql.DB, error) {
	// Ensure the target database exists (idempotent).
	admin, err := sql.Open("mysql", cfg.DSNNoDatabase())
	if err != nil {
		return nil, fmt.Errorf("open admin conn: %w", err)
	}
	adminCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := admin.ExecContext(adminCtx, "CREATE DATABASE IF NOT EXISTS `"+cfg.Name+"`"); err != nil {
		_ = admin.Close()
		return nil, fmt.Errorf("create database: %w", err)
	}
	_ = admin.Close()

	db, err := sql.Open("mysql", cfg.DSN())
	if err != nil {
		return nil, fmt.Errorf("open conn: %w", err)
	}
	db.SetMaxOpenConns(cfg.MaxOpenConns)
	db.SetMaxIdleConns(cfg.MaxIdleConns)
	db.SetConnMaxLifetime(cfg.ConnMaxLifetime)

	pingCtx, cancel2 := context.WithTimeout(ctx, 5*time.Second)
	defer cancel2()
	if err := db.PingContext(pingCtx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping: %w", err)
	}
	return db, nil
}
