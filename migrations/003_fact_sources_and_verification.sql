-- Evidence for a fact, and the last time an agent checked it (ADR-0017).
-- Existing facts have no sources and have never been verified.
ALTER TABLE facts
    ADD COLUMN IF NOT EXISTS sources               JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS last_verified_at      TIMESTAMPTZ NULL,
    ADD COLUMN IF NOT EXISTS last_verified_by      TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS last_verified_agent   TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS last_verified_commits JSONB NOT NULL DEFAULT '{}'::jsonb;
