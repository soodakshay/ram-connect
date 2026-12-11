package store

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrUnavailable marks trouble talking to the database, as opposed to
// what's in it.
var ErrUnavailable = errors.New("the database is unavailable")

// databaseTrouble labels a failed database call. A call cut short because
// the request was given up (the browser left, or dropped a picture it no
// longer shows) isn't the database's fault, so it keeps only the
// cancellation and isn't marked ErrUnavailable.
func databaseTrouble(doing string, err error) error {
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("%s: %w", doing, err)
	}
	return fmt.Errorf("%s: %w: %w", doing, ErrUnavailable, err)
}

// Postgres keeps ram-connect's state in a Postgres database.
type Postgres struct {
	pool   *pgxpool.Pool
	sealer sealer
}

//go:embed migrations/*.sql
var migrationFiles embed.FS

// migration is one embedded SQL file. Its name starts with its version:
// 001_first_tables.sql is version 1.
type migration struct {
	version int
	sql     string
}

// Two servers starting at once take turns migrating, holding this lock.
const migrationLock = 7_243_001

// OpenPostgres connects, and brings the tables up to date. The sealing key
// encrypts the Ram session; it must be 32 bytes and kept out of the
// database. Errors never include the database URL, which may hold a
// password.
func OpenPostgres(ctx context.Context, databaseURL string, sealingKey []byte) (*Postgres, error) {
	sessionSealer, err := newSealer(sealingKey)
	if err != nil {
		return nil, err
	}
	// Connecting happens later, so this only fails on a URL pgx can't read.
	// Its error would quote the URL, so it isn't passed on.
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, errors.New("reading the database URL: it isn't one Postgres understands")
	}
	if err := migrate(ctx, pool, embeddedMigrations()); err != nil {
		pool.Close()
		return nil, err
	}
	postgres := &Postgres{pool: pool, sealer: sessionSealer}
	if err := postgres.resealRenamedPurposes(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return postgres, nil
}

// Close lets go of the database connections.
func (p *Postgres) Close() {
	p.pool.Close()
}

// embeddedMigrations ignores read errors: the files are compiled in, and
// the build fails if they're missing or misnamed.
func embeddedMigrations() []migration {
	entries, _ := migrationFiles.ReadDir("migrations")
	migrations := make([]migration, 0, len(entries))
	for _, entry := range entries {
		version, _ := strconv.Atoi(entry.Name()[:3])
		sql, _ := migrationFiles.ReadFile("migrations/" + entry.Name())
		migrations = append(migrations, migration{version: version, sql: string(sql)})
	}
	return migrations
}

func migrate(ctx context.Context, pool *pgxpool.Pool, migrations []migration) error {
	_, err := pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version integer PRIMARY KEY,
		applied_at timestamptz NOT NULL DEFAULT now()
	)`)
	if err != nil {
		return fmt.Errorf("reaching the database: %w", err)
	}
	for _, next := range migrations {
		if err := applyMigration(ctx, pool, next); err != nil {
			return fmt.Errorf("updating the tables to version %d: %w", next.version, err)
		}
	}
	return nil
}

// applyMigration runs one migration and records it, in one transaction, or
// does nothing if it already ran.
func applyMigration(ctx context.Context, pool *pgxpool.Pool, next migration) error {
	transaction, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = transaction.Rollback(ctx) }()

	var alreadyApplied bool
	err = transaction.QueryRow(ctx, `SELECT pg_advisory_xact_lock($1),
		EXISTS (SELECT 1 FROM schema_migrations WHERE version = $2)`, migrationLock, next.version).Scan(nil, &alreadyApplied)
	if err != nil {
		return err
	}
	if alreadyApplied {
		return nil
	}
	if _, err := transaction.Exec(ctx, next.sql); err != nil {
		return err
	}
	if _, err := transaction.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ($1)`, next.version); err != nil {
		return err
	}
	return transaction.Commit(ctx)
}
