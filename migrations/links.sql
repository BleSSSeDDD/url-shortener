-- New options must not change the canonical, permanent link for an existing URL.
SELECT pg_advisory_xact_lock(930114);
DO $$
BEGIN
    IF to_regclass('link_visits') IS NULL THEN
        ALTER TABLE urls_and_codes
            ALTER COLUMN code TYPE VARCHAR(32),
            ADD COLUMN is_custom BOOLEAN NOT NULL DEFAULT false,
            ADD COLUMN expires_at TIMESTAMPTZ;

        DROP INDEX idx_url;
        CREATE UNIQUE INDEX permanent_url ON urls_and_codes(url)
            WHERE NOT is_custom AND expires_at IS NULL;

        CREATE TABLE link_visits (
            event_id TEXT PRIMARY KEY,
            code VARCHAR(32) NOT NULL REFERENCES urls_and_codes(code),
            visited_at TIMESTAMPTZ NOT NULL
        );
        CREATE INDEX visits_by_code ON link_visits(code, visited_at);
    END IF;
END $$;
