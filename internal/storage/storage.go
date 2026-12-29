// Package storage provides database access.
package storage

import (
	"context"
	"database/sql"

	"github.com/BleSSSeDDD/url-shortener/internal/service"
	_ "github.com/lib/pq" // blank import: registers the postgres driver with database/sql
)

// NewStorage builds the postgres-backed store for url/code pairs.
func NewStorage(db *sql.DB) (service.StorageGetter, service.StorageSetter) {
	pg := &postgres{postgres: db}
	return pg, pg
}

type postgres struct {
	postgres *sql.DB
}

// GetURLFromCode looks up the URL a short code points to.
func (db *postgres) GetURLFromCode(ctx context.Context, code string) (originalURL string, err error) {
	row := db.postgres.QueryRowContext(ctx, "SELECT url FROM urls_and_codes WHERE code = $1", code)
	err = row.Scan(&originalURL)
	return originalURL, err
}

// SetNewPair returns the existing code without rewriting the row on a duplicate.
func (db *postgres) SetNewPair(ctx context.Context, url string, code string) (string, error) {
	var resultCode string
	err := db.postgres.QueryRowContext(ctx,
		`WITH inserted AS (
            INSERT INTO urls_and_codes (url, code) VALUES ($1, $2)
            ON CONFLICT (url) DO NOTHING
            RETURNING code
        )
        SELECT code FROM inserted
        UNION ALL
        SELECT code FROM urls_and_codes WHERE url = $1
        LIMIT 1`,
		url, code,
	).Scan(&resultCode)

	// A concurrent insert can win the conflict after this statement took its
	// snapshot. A new statement sees the committed row.
	if err == sql.ErrNoRows {
		err = db.postgres.QueryRowContext(ctx, "SELECT code FROM urls_and_codes WHERE url = $1", url).Scan(&resultCode)
	}
	if err != nil {
		return "", err
	}
	return resultCode, nil
}
