-- Issue #34: how an approved "add" review that proposed supersedes relations
-- was decided. 1 = recorded as supersedes (the default), 0 = recorded as
-- related instead (approve with "supersede": false). NULL for pending and
-- rejected reviews, reviews without proposed supersedes, and reviews decided
-- before this migration. Builds only on the core reviews table (0005).
ALTER TABLE reviews ADD COLUMN supersede INTEGER CHECK (supersede IN (0, 1));
