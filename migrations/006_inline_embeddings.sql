-- Keep a new fact's embedding in its row when both fit in a page (ADR-0024).
-- By default PostgreSQL moves values out of any row over 2 kB, and an exact
-- search then looks up every embedding separately. Existing rows are not
-- rewritten, so this is instant on a table of any size.
ALTER TABLE facts SET (toast_tuple_target = 8160);
