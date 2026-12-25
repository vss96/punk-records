-- Facts that wait for a maintainer's review (ADR-0021). A proposed fact
-- becomes active when approved and archived when rejected, and
-- supersedes_fact_id is the fact it replaces once approved. reviewed_by_key is
-- empty for a review with PUNK_API_KEY, which has no name.
ALTER TABLE facts
    DROP CONSTRAINT IF EXISTS facts_status_check,
    ADD CONSTRAINT facts_status_check CHECK (status IN ('active', 'superseded', 'archived', 'proposed')),
    ADD COLUMN IF NOT EXISTS supersedes_fact_id UUID NULL REFERENCES facts(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS reviewed_by_key    TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS reviewed_at        TIMESTAMPTZ NULL;

CREATE INDEX IF NOT EXISTS idx_facts_proposed
    ON facts (company_id, created_at)
    WHERE status = 'proposed';

-- For ON DELETE SET NULL, as with idx_facts_superseded_by.
CREATE INDEX IF NOT EXISTS idx_facts_supersedes_fact_id
    ON facts (supersedes_fact_id)
    WHERE supersedes_fact_id IS NOT NULL;
