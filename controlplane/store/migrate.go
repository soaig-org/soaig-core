package store

import (
	"context"
	"embed"
	"fmt"
	"io/fs"

	"github.com/jackc/pgx/v5"
)

//go:embed migrations/*.sql
var migrations embed.FS

const createMigrations = `CREATE TABLE IF NOT EXISTS schema_migrations (
	name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`

// migrate applies the scripts that the database has not seen, in the order of
// their names. Instances that start together wait for each other.
func (s *Store) migrate(ctx context.Context) error {
	files, _ := fs.Glob(migrations, "migrations/*.sql") // only a bad pattern fails
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lock(ctx, tx, migrationLock); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, createMigrations); err != nil {
			return err
		}
		for _, file := range files {
			if err := applyMigration(ctx, tx, file); err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
		}
		return nil
	})
}

func applyMigration(ctx context.Context, tx pgx.Tx, file string) error {
	recorded, err := tx.Exec(ctx, "INSERT INTO schema_migrations (name) VALUES ($1) ON CONFLICT DO NOTHING", file)
	if err != nil || recorded.RowsAffected() == 0 {
		return err
	}
	script, err := migrations.ReadFile(file)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, string(script))
	return err
}
