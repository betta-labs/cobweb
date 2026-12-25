package app

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/betta-labs/cobweb/internal/config"
	"github.com/betta-labs/cobweb/internal/observability/logger"
)

// requireDatabase reports whether the given environment treats Postgres as a
// hard dependency. production and staging must fail fast on connection errors;
// development/test may continue in a degraded mode for local experimentation.
func requireDatabase(env string) bool {
	switch env {
	case "production", "staging":
		return true
	default:
		return false
	}
}

// openDatabase parses the configured DSN, opens a pool, pings it, and runs
// auto-migrations. Behaviour on failure:
//
//   - production / staging: returns a non-nil error (caller must not start servers)
//   - development / test:   logs a warning and returns (nil, nil) so the process
//     can still boot in degraded mode (no auth, no persistence)
func openDatabase(ctx context.Context, cfg *config.Config, log *logger.Logger) (*pgxpool.Pool, error) {
	if cfg.Database.URL == "" {
		if requireDatabase(cfg.App.Env) {
			return nil, fmt.Errorf("app: database URL is required in %s (set COBWEB_DATABASE_URL)", cfg.App.Env)
		}
		log.Warn("no database URL configured; running in degraded mode without persistence or API-key auth")
		return nil, nil
	}

	poolCfg, err := pgxpool.ParseConfig(cfg.Database.URL)
	if err != nil {
		if requireDatabase(cfg.App.Env) {
			return nil, fmt.Errorf("app: invalid database URL: %w", err)
		}
		log.Warn("invalid database URL; running in degraded mode", logger.Err(err))
		return nil, nil
	}

	poolCfg.MaxConns = int32(cfg.Database.MaxOpenConns)
	poolCfg.MinConns = int32(cfg.Database.MaxIdleConns)
	if cfg.Database.ConnMaxLifetime > 0 {
		poolCfg.MaxConnLifetime = cfg.Database.ConnMaxLifetime
	}

	connectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	pool, err := pgxpool.NewWithConfig(connectCtx, poolCfg)
	if err != nil {
		if requireDatabase(cfg.App.Env) {
			return nil, fmt.Errorf("app: postgres connection failed: %w", err)
		}
		log.Warn("postgres connection failed; running in degraded mode without DB", logger.Err(err))
		return nil, nil
	}

	pingCtx, pingCancel := context.WithTimeout(ctx, 5*time.Second)
	defer pingCancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		if requireDatabase(cfg.App.Env) {
			return nil, fmt.Errorf("app: postgres ping failed: %w", err)
		}
		log.Warn("postgres ping failed; running in degraded mode without DB", logger.Err(err))
		return nil, nil
	}

	log.Info("postgres database pool connected",
		logger.Int("max_conns", cfg.Database.MaxOpenConns),
		logger.Int("min_conns", cfg.Database.MaxIdleConns),
	)

	if err := runAutoMigrations(ctx, pool, log); err != nil {
		if requireDatabase(cfg.App.Env) {
			pool.Close()
			return nil, fmt.Errorf("app: database migration failed: %w", err)
		}
		log.Warn("database migration failed in non-production mode", logger.Err(err))
	}
	EnsureMonthlyPartitions(ctx, pool, 3, log)
	return pool, nil
}

const migrationAdvisoryLockID int64 = 724910382

type migrationStep struct {
	version int
	file    string
}

// runAutoMigrations applies bundled SQL migrations under a PostgreSQL advisory
// lock with explicit version tracking in schema_migrations so multi-replica
// startups never race or replay already-applied DDL.
func runAutoMigrations(ctx context.Context, pool *pgxpool.Pool, log *logger.Logger) error {
	steps := []migrationStep{
		{version: 1, file: "migrations/000001_init.up.sql"},
		{version: 2, file: "migrations/000002_add_apikey_governance.up.sql"},
		{version: 3, file: "migrations/000003_add_apikey_concurrency.up.sql"},
		{version: 4, file: "migrations/000004_add_project_members.up.sql"},
		{version: 5, file: "migrations/000005_architecture_alignment.up.sql"},
		{version: 6, file: "migrations/000006_guardrail_notify.up.sql"},
		{version: 7, file: "migrations/000007_provider_notify.up.sql"},
		{version: 8, file: "migrations/000008_p0_hardening.up.sql"},
	}

	conn, err := pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire migration connection: %w", err)
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, migrationAdvisoryLockID); err != nil {
		return fmt.Errorf("acquire migration advisory lock: %w", err)
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = conn.Exec(unlockCtx, `SELECT pg_advisory_unlock($1)`, migrationAdvisoryLockID)
	}()

	if _, err := conn.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version    INTEGER     PRIMARY KEY,
			dirty      BOOLEAN     NOT NULL DEFAULT false,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)
	`); err != nil {
		return fmt.Errorf("ensure schema_migrations table: %w", err)
	}

	baselineLegacyMigrations(ctx, conn, log)

	for _, step := range steps {
		var alreadyApplied bool
		err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1 AND dirty = false)`, step.version).Scan(&alreadyApplied)
		if err != nil {
			return fmt.Errorf("check schema_migrations version %d: %w", step.version, err)
		}
		if alreadyApplied {
			continue
		}

		content, readErr := readMigrationFile(step.file)
		if readErr != nil {
			continue
		}

		sqlStr := strings.ReplaceAll(string(content), "-- +goose Up", "")
		tx, err := conn.Begin(ctx)
		if err != nil {
			return fmt.Errorf("begin migration %06d: %w", step.version, err)
		}

		if _, err := tx.Exec(ctx, sqlStr); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("execute migration %s: %w", step.file, err)
		}

		if _, err := tx.Exec(ctx, `
			INSERT INTO schema_migrations (version, dirty, applied_at)
			VALUES ($1, false, now())
			ON CONFLICT (version) DO UPDATE SET dirty = false, applied_at = now()
		`, step.version); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("record migration %06d: %w", step.version, err)
		}

		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("commit migration %06d: %w", step.version, err)
		}
		log.Info("database migration applied", logger.Int("version", step.version), logger.String("file", step.file))
	}

	// Ensure UNIQUE constraint on provider_credentials(provider_id) for ON CONFLICT upsert.
	_, _ = conn.Exec(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS provider_credentials_provider_id_key ON provider_credentials (provider_id)`)
	return nil
}

func readMigrationFile(file string) ([]byte, error) {
	if content, err := os.ReadFile(file); err == nil {
		return content, nil
	}
	return os.ReadFile("/app/" + file)
}

// baselineLegacyMigrations marks versions 1..7 when upgrading an existing DB
// initialized by the prior best-effort runner that had no schema_migrations table.
func baselineLegacyMigrations(ctx context.Context, conn *pgxpool.Conn, log *logger.Logger) {
	var count int
	if err := conn.QueryRow(ctx, `SELECT COUNT(*) FROM schema_migrations`).Scan(&count); err != nil || count > 0 {
		return
	}

	var hasOrgs bool
	if err := conn.QueryRow(ctx, `SELECT to_regclass('public.organizations') IS NOT NULL`).Scan(&hasOrgs); err != nil || !hasOrgs {
		return
	}

	checks := []struct {
		version int
		sql     string
	}{
		{1, `SELECT to_regclass('public.usage_events') IS NOT NULL`},
		{2, `SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'api_keys' AND column_name = 'rpm_limit')`},
		{3, `SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'api_keys' AND column_name = 'max_concurrency')`},
		{4, `SELECT to_regclass('public.project_members') IS NOT NULL`},
		{5, `SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'api_keys' AND column_name = 'owner_user_id')`},
		{6, `SELECT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'guardrail_rules_notify')`},
		{7, `SELECT EXISTS (SELECT 1 FROM pg_trigger WHERE tgname = 'providers_notify')`},
	}

	for _, c := range checks {
		var ok bool
		if err := conn.QueryRow(ctx, c.sql).Scan(&ok); err == nil && ok {
			_, _ = conn.Exec(ctx, `INSERT INTO schema_migrations (version, dirty, applied_at) VALUES ($1, false, now()) ON CONFLICT DO NOTHING`, c.version)
		}
	}
	log.Info("baselined existing schema versions into schema_migrations")
}

// EnsureMonthlyPartitions pre-creates future monthly range partitions for
// partitioned usage_events and request_audit_logs tables so inserts never pile
// into the DEFAULT partition. Safe no-op if tables are not partitioned.
func EnsureMonthlyPartitions(ctx context.Context, pool *pgxpool.Pool, monthsAhead int, log *logger.Logger) {
	if pool == nil || monthsAhead < 0 {
		return
	}
	tables := []string{"usage_events", "request_audit_logs"}
	now := time.Now().UTC()
	baseMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)

	for _, tbl := range tables {
		var relkind string
		err := pool.QueryRow(ctx, `
			SELECT c.relkind::text
			FROM pg_class c
			JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = 'public' AND c.relname = $1
		`, tbl).Scan(&relkind)
		if err != nil || relkind != "p" {
			continue
		}

		for m := 0; m <= monthsAhead; m++ {
			start := baseMonth.AddDate(0, m, 0)
			end := start.AddDate(0, 1, 0)
			partName := fmt.Sprintf("%s_%04d_%02d", tbl, start.Year(), int(start.Month()))
			stmt := fmt.Sprintf(
				`CREATE TABLE IF NOT EXISTS %s PARTITION OF %s FOR VALUES FROM ('%s') TO ('%s')`,
				partName, tbl, start.Format(time.RFC3339), end.Format(time.RFC3339),
			)
			if _, pErr := pool.Exec(ctx, stmt); pErr != nil && log != nil {
				log.Warn("ensure partition warning", logger.String("partition", partName), logger.Err(pErr))
			}
		}
	}
}
