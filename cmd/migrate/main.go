// Command migrate is the pre-install and pre-upgrade Job (LLD §8.1 item 4): it applies the platform-events and
// platform-audit migrations and then the service's own, over the direct connection of the migration role read from
// MIGRATION_DATABASE_URL_FILE.
package main

import (
	"context"
	"io"
	"io/fs"
	"os"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/cmd/internal/boot"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/db/migrations"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/config"
)

func main() {
	os.Exit(run(context.Background(), config.OSSource(), os.Stderr, migrations.FS))
}

func run(ctx context.Context, src config.Source, stderr io.Writer, files fs.FS) int {
	cfg, log, ok := boot.Start(config.Migrate, src, stderr)
	if !ok {
		return 1
	}
	dsn, err := cfg.Database.MigrationURLFile.Read()
	if err != nil {
		log.Error("migration failed", map[string]any{"error": err.Error()})
		return 1
	}
	if err := postgres.Migrate(ctx, dsn, files, log); err != nil {
		log.Error("migration failed", map[string]any{"error": err.Error()})
		return 1
	}
	log.Info("migrations applied", nil)
	return 0
}
