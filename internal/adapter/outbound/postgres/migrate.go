package postgres

import (
	"context"
	"fmt"
	"io/fs"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-audit/pkg/auditoutbox"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/outbox"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/migrate"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/internal/core/port"
)

const MigrationLockTimeout = 5 * time.Second

// Migrate applies the platform-events and platform-audit migrations, then the service's own, which add the tenant
// policies and grants of the library tables (LLD §7.1).
func Migrate(ctx context.Context, dsn string, migrations fs.FS, log port.Logger) error {
	logger := NewLogger(log)
	if err := outbox.ApplySchema(ctx, &migrate.Runner{DSN: dsn, Logger: logger, LockTimeout: MigrationLockTimeout}); err != nil {
		return fmt.Errorf("outbox migrations: %w", err)
	}
	if err := auditoutbox.ApplySchema(ctx, &migrate.Runner{DSN: dsn, Logger: logger, LockTimeout: MigrationLockTimeout}); err != nil {
		return fmt.Errorf("audit migrations: %w", err)
	}
	service := &migrate.Runner{FS: migrations, DSN: dsn, Logger: logger, LockTimeout: MigrationLockTimeout}
	if err := service.Up(ctx); err != nil {
		return fmt.Errorf("service migrations: %w", err)
	}
	return nil
}
