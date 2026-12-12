CREATE EXTENSION IF NOT EXISTS vector;
CREATE EXTENSION IF NOT EXISTS pgcrypto;

CREATE TABLE IF NOT EXISTS companies (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    slug       TEXT NOT NULL UNIQUE,
    name       TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS units (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    slug       TEXT NOT NULL,
    name       TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (company_id, slug),
    UNIQUE (company_id, id)
);

CREATE TABLE IF NOT EXISTS teams (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL,
    unit_id    UUID NOT NULL,
    slug       TEXT NOT NULL,
    name       TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    FOREIGN KEY (company_id, unit_id) REFERENCES units(company_id, id) ON DELETE CASCADE,
    UNIQUE (company_id, slug),
    UNIQUE (company_id, id)
);

CREATE TABLE IF NOT EXISTS functions (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    company_id UUID NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    slug       TEXT NOT NULL,
    name       TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (company_id, slug),
    UNIQUE (company_id, id)
);

CREATE TABLE IF NOT EXISTS facts (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    company_id        UUID NOT NULL REFERENCES companies(id) ON DELETE CASCADE,
    scope_type        TEXT NOT NULL CHECK (scope_type IN ('team', 'unit', 'function', 'company')),
    team_id           UUID NULL,
    unit_id           UUID NULL,
    function_id       UUID NULL,
    content           TEXT NOT NULL,
    summary           TEXT NOT NULL DEFAULT '',
    tags              TEXT[] NOT NULL DEFAULT '{}',
    metadata          JSONB NOT NULL DEFAULT '{}'::jsonb,
    source_session_id TEXT NOT NULL DEFAULT '',
    source_agent      TEXT NOT NULL DEFAULT '',
    created_by        TEXT NOT NULL DEFAULT '',
    confidence        REAL NOT NULL DEFAULT 1.0 CHECK (confidence > 0 AND confidence <= 1.0),
    status            TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'superseded', 'archived')),
    superseded_by     UUID NULL REFERENCES facts(id) ON DELETE SET NULL,
    expires_at        TIMESTAMPTZ NULL,
    embedding         vector NOT NULL,
    embedding_model   TEXT NOT NULL,
    embedding_dim     INT NOT NULL CHECK (embedding_dim > 0),
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    FOREIGN KEY (company_id, team_id) REFERENCES teams(company_id, id) ON DELETE CASCADE,
    FOREIGN KEY (company_id, unit_id) REFERENCES units(company_id, id) ON DELETE CASCADE,
    FOREIGN KEY (company_id, function_id) REFERENCES functions(company_id, id) ON DELETE CASCADE,
    CONSTRAINT chk_fact_scope_columns CHECK (
        (scope_type = 'team'     AND team_id IS NOT NULL AND unit_id IS NULL     AND function_id IS NULL) OR
        (scope_type = 'unit'     AND team_id IS NULL     AND unit_id IS NOT NULL AND function_id IS NULL) OR
        (scope_type = 'function' AND team_id IS NULL     AND unit_id IS NULL     AND function_id IS NOT NULL) OR
        (scope_type = 'company'  AND team_id IS NULL     AND unit_id IS NULL     AND function_id IS NULL)
    )
);

CREATE INDEX IF NOT EXISTS idx_facts_active_team
    ON facts (company_id, team_id, created_at DESC)
    WHERE status = 'active' AND scope_type = 'team';

CREATE INDEX IF NOT EXISTS idx_facts_active_unit
    ON facts (company_id, unit_id, created_at DESC)
    WHERE status = 'active' AND scope_type = 'unit';

CREATE INDEX IF NOT EXISTS idx_facts_active_function
    ON facts (company_id, function_id, created_at DESC)
    WHERE status = 'active' AND scope_type = 'function';

CREATE INDEX IF NOT EXISTS idx_facts_active_company
    ON facts (company_id, created_at DESC)
    WHERE status = 'active' AND scope_type = 'company';

CREATE INDEX IF NOT EXISTS idx_facts_tags_gin
    ON facts USING gin (tags)
    WHERE status = 'active';

CREATE INDEX IF NOT EXISTS idx_facts_expires_at
    ON facts (expires_at)
    WHERE status = 'active' AND expires_at IS NOT NULL;
