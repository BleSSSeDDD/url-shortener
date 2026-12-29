// Package migrations upgrades both fresh installations and existing Compose volumes.
package migrations

import (
	"context"
	"database/sql"
	_ "embed"
)

//go:embed links.sql
var links string

func Apply(ctx context.Context, db *sql.DB) error {
	// PostgreSQL executes this multi-statement query in one implicit transaction.
	_, err := db.ExecContext(ctx, links)
	return err
}
