-- Deleting a fact sets superseded_by to NULL on the facts it replaced
-- (ON DELETE SET NULL), which scanned the whole table for every deleted row.
CREATE INDEX IF NOT EXISTS idx_facts_superseded_by
    ON facts (superseded_by)
    WHERE superseded_by IS NOT NULL;
