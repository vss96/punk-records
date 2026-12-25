-- Named API keys (ADR-0021). Only the SHA-256 of a key's secret is stored. A
-- revoked key keeps its row and name, since facts name the key that wrote them.
CREATE TABLE IF NOT EXISTS api_keys (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name        TEXT NOT NULL UNIQUE,
    role        TEXT NOT NULL CHECK (role IN ('member', 'maintainer', 'admin')),
    company_id  UUID NULL REFERENCES companies(id) ON DELETE CASCADE,
    team_id     UUID NULL,
    secret_hash BYTEA NOT NULL UNIQUE CHECK (octet_length(secret_hash) = 32),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    revoked_at  TIMESTAMPTZ NULL,
    FOREIGN KEY (company_id, team_id) REFERENCES teams(company_id, id) ON DELETE CASCADE,
    CONSTRAINT chk_api_key_team CHECK (
        (role = 'admin' AND company_id IS NULL AND team_id IS NULL) OR
        (role <> 'admin' AND company_id IS NOT NULL AND team_id IS NOT NULL)
    )
);

-- The key a fact was written with. Empty for facts written before this
-- migration, with PUNK_API_KEY, or with no key.
ALTER TABLE facts ADD COLUMN IF NOT EXISTS created_by_key TEXT NOT NULL DEFAULT '';
