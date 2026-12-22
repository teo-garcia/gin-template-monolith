// Command migrate applies database migrations.
//
// It is a separate binary from the API on purpose: migrations run as a
// pre-deploy step, before the new application version starts. They must never
// run from app startup, a request handler, a seed script, or test setup.
//
//	migrate up       # apply pending migrations (idempotent)
//	migrate down     # roll everything back (local/test only)
//	migrate version  # print the current schema version
package main

import (
	"os"

	"github.com/teo-garcia/gin-template-monolith/internal/config"
	"github.com/teo-garcia/gin-template-monolith/internal/shared/database"
	"github.com/teo-garcia/gin-template-monolith/internal/shared/logging"
)

func main() {
	if failure := run(os.Args[1:]); failure != "" {
		logging.Bootstrap().Error("migrate failed", "error_kind", failure)
		os.Exit(1)
	}
}

func run(args []string) string {
	command := "up"
	if len(args) > 0 {
		command = args[0]
	}

	cfg, err := config.Load()
	if err != nil {
		return "configuration"
	}

	cfg.Log.Level = "info" // Always report the schema version, even with a quiet server log level.
	logger := logging.New(cfg)
	migrator, err := database.NewMigrator(cfg.Database.URL)
	if err != nil {
		return "database_connect"
	}
	defer func() {
		if err := migrator.Close(); err != nil {
			logging.Bootstrap().Warn("closing migrator failed")
		}
	}()

	version, dirty, err := migrator.Version()
	if err != nil {
		return "read_version"
	}
	// A dirty schema means a previous migration failed part-way. Continuing
	// would compound an unknown state, so stop and demand a human.
	if dirty && command != "version" {
		return "dirty_schema"
	}

	switch command {
	case "up":
		if err := migrator.Up(); err != nil {
			return "migrate_up"
		}
		newVersion, _, err := migrator.Version()
		if err != nil {
			return "read_version"
		}
		if newVersion == version {
			logger.Info("no pending migrations", "version", version)
		} else {
			logger.Info("migrated schema", "from", version, "version", newVersion)
		}
		return ""

	case "down":
		if cfg.IsProduction() {
			return "production_rollback_refused"
		}
		if err := migrator.Down(); err != nil {
			return "migrate_down"
		}
		logger.Info("rolled back all migrations")
		return ""

	case "version":
		logger.Info("schema version", "version", version, "dirty", dirty)
		return ""

	default:
		return "unknown_command"
	}
}
