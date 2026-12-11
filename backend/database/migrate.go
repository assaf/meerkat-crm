package database

import (
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"meerkat/logger"
	"strconv"
	"strings"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database"
	pgmig "github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	_ "github.com/jackc/pgx/v5/stdlib"
	gormpostgres "gorm.io/driver/postgres"
	"gorm.io/gorm"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

//go:embed migrations_postgres/*.sql
var migrationsPostgresFS embed.FS

// dialect is "sqlite" or "postgres", set by the InitDB* entry point in use.
// Controllers branch on IsPostgres for dialect-specific SQL (full-text search).
var dialect = "sqlite"

// IsPostgres reports whether the active connection is PostgreSQL.
func IsPostgres() bool { return dialect == "postgres" }

// InitDB initializes the database connection and runs migrations
func InitDB(dbPath string) (*gorm.DB, error) {
	dialect = "sqlite"
	// Open database connection for migrations
	sqlDB, err := sql.Open("sqlite", migrationDSN(dbPath))
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}
	defer sqlDB.Close()

	// Run migrations
	if err := RunMigrations(sqlDB); err != nil {
		return nil, fmt.Errorf("failed to run migrations: %w%s", err, storageHint(err))
	}
	// Databases written while foreign keys were off may hold orphan rows.
	warnForeignKeyViolations(sqlDB, dbPath)

	// Open GORM connection
	db, err := gorm.Open(sqlite.Open(appDSN(dbPath)), &gorm.Config{})
	if err != nil {
		return nil, fmt.Errorf("failed to connect with GORM: %w", err)
	}

	return db, nil
}

// Connection settings, applied by the driver to every pooled connection.
//
//   - busy_timeout=5000: a connection that finds the database locked waits up to
//     5s instead of failing at once. The driver defaults to this too; it is set
//     here because _txlock=immediate below relies on it.
//   - journal_mode=WAL: readers no longer block on a writer, and a commit appends
//     to the -wal file instead of rewriting pages. It persists in the database file.
//     The -wal and -shm files must stay next to the database.
//   - synchronous=NORMAL: in WAL mode a crash can lose the last commits but never
//     corrupts the database, and commits skip one fsync each.
//   - foreign_keys=ON: the schema's REFERENCES and ON DELETE CASCADE take effect.
//   - _txlock=immediate: every transaction takes the write lock at BEGIN. By default
//     a transaction starts as a reader and upgrades on its first write; when another
//     connection is already writing, that upgrade fails with SQLITE_BUSY at once,
//     because waiting while holding a read lock could deadlock. With BEGIN IMMEDIATE
//     the wait happens at BEGIN, where busy_timeout applies.
const (
	pragmaBusyTimeout = "_pragma=busy_timeout(5000)"
	pragmaWAL         = "_pragma=journal_mode(WAL)"
	pragmaSyncNormal  = "_pragma=synchronous(NORMAL)"
	pragmaForeignKeys = "_pragma=foreign_keys(1)"
	txLockImmediate   = "_txlock=immediate"
)

// appDSN is the DSN of the application's connection pool.
func appDSN(dbPath string) string {
	return withDSNParams(dbPath, pragmaBusyTimeout, pragmaWAL, pragmaSyncNormal, pragmaForeignKeys, txLockImmediate)
}

// migrationDSN leaves foreign keys off: migrations recreate tables, which with
// enforcement on would cascade deletes into, or fail on, the dependent rows.
func migrationDSN(dbPath string) string {
	return withDSNParams(dbPath, pragmaBusyTimeout, pragmaWAL, pragmaSyncNormal)
}

func withDSNParams(dbPath string, params ...string) string {
	sep := "?"
	if strings.Contains(dbPath, "?") {
		sep = "&"
	}
	return dbPath + sep + strings.Join(params, "&")
}

// storageHint explains the errors SQLite gives when the database sits on a
// filesystem without the shared memory and locking WAL needs (NFS, SMB). They
// surface on the first query, which is the migration run.
func storageHint(err error) string {
	msg := strings.ToLower(err.Error())
	for _, symptom := range []string{"disk i/o error", "unable to open database file", "locking protocol"} {
		if strings.Contains(msg, symptom) {
			return " (the database runs in WAL mode, which needs a local disk or Docker volume: " +
				"if SQLITE_DB_PATH is on an NFS or SMB mount, move it; otherwise check that its directory exists and is writable)"
		}
	}
	return ""
}

// foreignKeyViolations counts the rows PRAGMA foreign_key_check reports, per
// "table -> parent". It holds no row data.
func foreignKeyViolations(db *sql.DB) (map[string]int, error) {
	rows, err := db.Query("PRAGMA foreign_key_check")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var table, parent string
		var rowid, fkid sql.NullInt64
		if err := rows.Scan(&table, &rowid, &parent, &fkid); err != nil {
			return nil, err
		}
		counts[table+" -> "+parent]++
	}
	return counts, rows.Err()
}

func warnForeignKeyViolations(db *sql.DB, dbPath string) {
	counts, err := foreignKeyViolations(db)
	if err != nil {
		logger.Warn().Err(err).Msg("Could not run the foreign key check")
		return
	}
	// The check runs on every start (it takes milliseconds on a CRM-sized database),
	// so the warning repeats until the rows are cleaned up.
	for relation, n := range counts {
		logger.Warn().Str("relation", relation).Str("db", dbPath).Int("rows", n).
			Msgf(`Rows reference a parent that no longer exists; changing them can fail now that foreign keys are enforced. `+
				`List them with: sqlite3 %q "PRAGMA foreign_key_check", then delete them or point them at an existing parent`, dbPath)
	}
}

// applyMigrations runs pending migrations on an instance, retrying a dirty one.
func applyMigrations(m *migrate.Migrate) error {
	// Get current version
	version, dirty, err := m.Version()
	if err != nil && err != migrate.ErrNilVersion {
		return fmt.Errorf("failed to get migration version: %w", err)
	}

	if dirty {
		// Dirty means migration `version` failed. Each migration runs in one
		// transaction, so nothing of it was applied: step back and let Up run it
		// again. Forcing `version` itself would mark the failed migration as done
		// and silently leave its changes out of the schema.
		previous := int(version) - 1
		if previous < 1 {
			previous = database.NilVersion
		}
		logger.Warn().Uint("version", version).Msg("Database is in dirty state, retrying the failed migration")
		if err := m.Force(previous); err != nil {
			return fmt.Errorf("failed to reset dirty migration state: %w", err)
		}
	}

	// Run migrations
	if err := m.Up(); err != nil && err != migrate.ErrNoChange {
		return fmt.Errorf("failed to apply migrations: %w", err)
	}

	// Get final version
	version, _, err = m.Version()
	if err != nil && err != migrate.ErrNilVersion {
		return fmt.Errorf("failed to get final version: %w", err)
	}

	if err == migrate.ErrNilVersion {
		logger.Info().Msg("No migrations applied (database is empty)")
	} else {
		logger.Info().Uint("version", version).Msg("Migrations applied successfully")
	}

	return nil
}

// RunMigrations runs all pending SQLite migrations.
func RunMigrations(db *sql.DB) error {
	driver, err := withInstance(db, &sqliteConfig{})
	if err != nil {
		return fmt.Errorf("failed to create migration driver: %w", err)
	}

	sourceDriver, err := iofs.New(migrationsFS, "migrations")
	if err != nil {
		return fmt.Errorf("failed to create migration source: %w", err)
	}

	m, err := migrate.NewWithInstance("iofs", sourceDriver, "sqlite", driver)
	if err != nil {
		return fmt.Errorf("failed to create migration instance: %w", err)
	}

	return applyMigrations(m)
}

// RunPostgresMigrations runs all pending PostgreSQL migrations.
func RunPostgresMigrations(db *sql.DB) error {
	driver, err := pgmig.WithInstance(db, &pgmig.Config{})
	if err != nil {
		return fmt.Errorf("failed to create migration driver: %w", err)
	}

	sourceDriver, err := iofs.New(migrationsPostgresFS, "migrations_postgres")
	if err != nil {
		return fmt.Errorf("failed to create migration source: %w", err)
	}

	m, err := migrate.NewWithInstance("iofs", sourceDriver, "postgres", driver)
	if err != nil {
		return fmt.Errorf("failed to create migration instance: %w", err)
	}

	return applyMigrations(m)
}

// InitDBPostgres initializes the PostgreSQL connection and runs migrations.
func InitDBPostgres(dsn string) (*gorm.DB, error) {
	dialect = "postgres"
	if err := runPostgresMigrations(dsn); err != nil {
		return nil, err
	}
	return openGORMPostgres(dsn)
}

// OpenPostgres opens the PostgreSQL connection without paying full migration
// setup on every (serverless) cold start: it checks the applied schema
// version with one query and only runs migrations when the database is
// behind, dirty, or has no schema_migrations table yet.
func OpenPostgres(dsn string) (*gorm.DB, error) {
	dialect = "postgres"
	db, err := openGORMPostgres(dsn)
	if err != nil {
		return nil, err
	}
	latest, err := postgresLatestVersion()
	if err != nil {
		return nil, err
	}
	var row struct {
		Version int64
		Dirty   bool
	}
	err = db.Raw("SELECT version, dirty FROM schema_migrations LIMIT 1").Scan(&row).Error
	if err == nil && !row.Dirty && row.Version >= int64(latest) {
		return db, nil
	}
	if err := runPostgresMigrations(dsn); err != nil {
		return nil, err
	}
	return db, nil
}

func runPostgresMigrations(dsn string) error {
	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		return fmt.Errorf("failed to open database: %w", err)
	}
	defer sqlDB.Close()

	// Extensions the converted migrations rely on (citext for the former
	// SQLite COLLATE NOCASE columns). unaccent is created by migration 41.
	for _, ext := range []string{"citext"} {
		if _, err := sqlDB.Exec("CREATE EXTENSION IF NOT EXISTS " + ext); err != nil {
			return fmt.Errorf("failed to enable extension %s: %w", ext, err)
		}
	}
	return RunPostgresMigrations(sqlDB)
}

func postgresLatestVersion() (uint, error) {
	entries, err := fs.ReadDir(migrationsPostgresFS, "migrations_postgres")
	if err != nil {
		return 0, fmt.Errorf("reading postgres migrations: %w", err)
	}
	var latest uint
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".up.sql") {
			continue
		}
		prefix, _, ok := strings.Cut(name, "_")
		if !ok {
			continue
		}
		v, err := strconv.ParseUint(prefix, 10, 32)
		if err != nil {
			return 0, fmt.Errorf("parsing migration %q: %w", name, err)
		}
		if uint(v) > latest {
			latest = uint(v)
		}
	}
	return latest, nil
}

// openGORMPostgres opens the pooled GORM connection. The pool is kept tiny
// because on serverless platforms each function instance opens its own pool
// against a pooled (PgBouncer) endpoint.
func openGORMPostgres(dsn string) (*gorm.DB, error) {
	db, err := gorm.Open(gormpostgres.Open(dsn), &gorm.Config{})
	if err != nil {
		return nil, fmt.Errorf("failed to connect with GORM: %w", err)
	}
	if pooled, err := db.DB(); err == nil {
		pooled.SetMaxOpenConns(5)
		pooled.SetMaxIdleConns(2)
		pooled.SetConnMaxLifetime(5 * time.Minute)
	}
	return db, nil
}

// MigrateDown rolls back the last migration (use with caution)
func MigrateDown(dbPath string) error {
	sqlDB, err := sql.Open("sqlite", migrationDSN(dbPath))
	if err != nil {
		return fmt.Errorf("failed to open database: %w", err)
	}
	defer sqlDB.Close()

	driver, err := withInstance(sqlDB, &sqliteConfig{})
	if err != nil {
		return fmt.Errorf("failed to create migration driver: %w", err)
	}

	sourceDriver, err := iofs.New(migrationsFS, "migrations")
	if err != nil {
		return fmt.Errorf("failed to create migration source: %w", err)
	}

	m, err := migrate.NewWithInstance("iofs", sourceDriver, "sqlite", driver)
	if err != nil {
		return fmt.Errorf("failed to create migration instance: %w", err)
	}

	if err := m.Steps(-1); err != nil {
		return fmt.Errorf("failed to rollback migration: %w", err)
	}

	logger.Info().Msg("Migration rolled back successfully")
	return nil
}
