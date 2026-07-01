// Command migrate applies the TiDB schema migrations.
//
// Usage:
//
//	migrate [up|down|status|version|reset] [flags]
package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"nobitex-exchange/internal/config"
	"nobitex-exchange/internal/repos/tidb"
	"nobitex-exchange/migrations"

	"github.com/pressly/goose/v3"
)

func main() {
	configFolder := flag.String("config-folder", "./config", "folder containing the config file")
	configName := flag.String("config-name", "config", "config file name (without extension)")
	flag.Parse()

	command := flag.Arg(0)
	if command == "" {
		command = "up"
	}

	cfg, err := config.Load(*configFolder, *configName)
	if err != nil {
		fail("load config: %v", err)
	}

	db, err := tidb.Open(context.Background(), cfg.Database)
	if err != nil {
		fail("open tidb: %v", err)
	}
	defer func() { _ = db.Close() }()

	goose.SetBaseFS(migrations.FS)
	if err := goose.SetDialect("mysql"); err != nil {
		fail("set dialect: %v", err)
	}

	switch command {
	case "up":
		err = goose.Up(db, migrations.Dir)
	case "down":
		err = goose.Down(db, migrations.Dir)
	case "status":
		err = goose.Status(db, migrations.Dir)
	case "version":
		err = goose.Version(db, migrations.Dir)
	case "reset":
		err = goose.Reset(db, migrations.Dir)
	default:
		fail("unknown command %q (want up|down|status|version|reset)", command)
	}
	if err != nil {
		fail("%s: %v", command, err)
	}
	fmt.Printf("migrate %s: ok\n", command)
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
