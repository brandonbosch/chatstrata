-- chatstrata schema v11: conversations still to be projected (ADR 0014).
--
-- Indexing a segment and projecting its conversations are separate steps. A
-- row is added in the transaction that marks a segment indexed and removed
-- once the conversation is projected, so a crash or a failed projection in
-- between is retried instead of forgotten.
CREATE TABLE IF NOT EXISTS pending_projections (
    source_id VARCHAR NOT NULL,
    scope VARCHAR NOT NULL,
    locator VARCHAR NOT NULL,
    PRIMARY KEY (source_id, scope, locator)
);
