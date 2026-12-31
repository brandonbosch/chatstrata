-- chatstrata schema 12: the SQLite baseline (ADR 0016). It has the tables,
-- columns and views of the retired DuckDB migrations 0001-0011, so saved SQL
-- keeps working. Later migrations continue from 0013.
--
-- Timestamps are UTC text in one fixed-width form, so text order is time
-- order. Their types, and JSON's, contain TEXT: a column declared TIMESTAMP or
-- JSON would have numeric affinity.

CREATE TABLE meta (
    key TEXT NOT NULL PRIMARY KEY,
    value TEXT NOT NULL
) WITHOUT ROWID;

CREATE TABLE sources (
    id TEXT NOT NULL PRIMARY KEY,     -- e.g. "claude_code", "claude_export"
    name TEXT NOT NULL,               -- display name
    adapter_version TEXT,
    first_seen TIMESTAMP TEXT NOT NULL DEFAULT (strftime('%Y-%m-%d %H:%M:%f', 'now') || '000Z') CHECK (first_seen IS NULL OR first_seen GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9] [0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'),
    last_ingested TIMESTAMP TEXT CHECK (last_ingested IS NULL OR last_ingested GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9] [0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'),
    config JSON TEXT
);

CREATE TABLE conversations (
    id TEXT NOT NULL PRIMARY KEY,     -- deterministic UUID
    source_id TEXT NOT NULL REFERENCES sources(id),
    source_native_id TEXT NOT NULL,   -- the id assigned by the source
    title TEXT,
    project TEXT,                     -- workspace/project/cwd if applicable
    started_at TIMESTAMP TEXT CHECK (started_at IS NULL OR started_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9] [0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'),
    ended_at TIMESTAMP TEXT CHECK (ended_at IS NULL OR ended_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9] [0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'),
    message_count INTEGER NOT NULL DEFAULT 0,
    content_hash TEXT,
    raw_path TEXT,                    -- where the original data lives on disk
    metadata JSON TEXT,
    ingested_at TIMESTAMP TEXT NOT NULL DEFAULT (strftime('%Y-%m-%d %H:%M:%f', 'now') || '000Z') CHECK (ingested_at IS NULL OR ingested_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9] [0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'),
    source_file_mtime REAL,
    UNIQUE (source_id, source_native_id)
);
CREATE INDEX idx_conversations_started ON conversations(started_at);
CREATE INDEX idx_conversations_project ON conversations(project);

CREATE TABLE messages (
    id TEXT NOT NULL PRIMARY KEY,
    conversation_id TEXT NOT NULL REFERENCES conversations(id),
    source_native_id TEXT,
    parent_message_id TEXT,           -- for tree-shaped histories
    role TEXT NOT NULL,               -- user, assistant, system, tool
    model TEXT,
    created_at TIMESTAMP TEXT CHECK (created_at IS NULL OR created_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9] [0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'),
    sequence_index INTEGER NOT NULL,  -- order within conversation
    metadata JSON TEXT,
    UNIQUE (conversation_id, sequence_index)
);
CREATE INDEX idx_messages_created ON messages(created_at);
CREATE INDEX idx_messages_role ON messages(role);

CREATE TABLE content_blocks (
    id TEXT NOT NULL UNIQUE,
    message_id TEXT NOT NULL REFERENCES messages(id),
    block_index INTEGER NOT NULL,     -- order within the message
    type TEXT NOT NULL,               -- text | tool_use | tool_result | thinking | image | attachment
    text TEXT,
    tool_name TEXT,
    tool_use_id TEXT,                 -- ties tool_use to tool_result
    payload JSON TEXT,
    -- The search index refers to rows by this number, which unlike an implicit
    -- rowid survives VACUUM. It is last so SELECT * keeps its column order.
    block_rowid INTEGER PRIMARY KEY,
    UNIQUE (message_id, block_index)
);
CREATE INDEX idx_content_type ON content_blocks(type);
CREATE INDEX idx_content_tool_name ON content_blocks(tool_name);
CREATE INDEX idx_content_tool_use ON content_blocks(tool_use_id) WHERE tool_use_id IS NOT NULL;

-- Full-text index over content_blocks.text, kept current by the triggers.
CREATE VIRTUAL TABLE search_index USING fts5(
    text, content='content_blocks', content_rowid='block_rowid',
    tokenize='porter unicode61 remove_diacritics 2'
);
CREATE TRIGGER content_blocks_search_insert AFTER INSERT ON content_blocks BEGIN
    INSERT INTO search_index(rowid, text) VALUES (new.block_rowid, new.text);
END;
CREATE TRIGGER content_blocks_search_delete AFTER DELETE ON content_blocks BEGIN
    INSERT INTO search_index(search_index, rowid, text) VALUES ('delete', old.block_rowid, old.text);
END;
CREATE TRIGGER content_blocks_search_update AFTER UPDATE OF text ON content_blocks BEGIN
    INSERT INTO search_index(search_index, rowid, text) VALUES ('delete', old.block_rowid, old.text);
    INSERT INTO search_index(rowid, text) VALUES (new.block_rowid, new.text);
END;

-- Every tool call as a row.
CREATE VIEW tool_calls AS
SELECT
    cb.id AS call_id,
    cb.tool_use_id,
    cb.tool_name,
    cb.payload AS input,
    m.id AS message_id,
    m.conversation_id,
    m.created_at,
    c.project,
    c.source_id
FROM content_blocks cb
JOIN messages m ON m.id = cb.message_id
JOIN conversations c ON c.id = m.conversation_id
WHERE cb.type = 'tool_use';

CREATE TABLE attachments (
    id TEXT NOT NULL PRIMARY KEY,
    message_id TEXT NOT NULL REFERENCES messages(id),
    filename TEXT,
    mime_type TEXT,
    storage_path TEXT,
    source_url TEXT,
    content_hash TEXT,
    size_bytes INTEGER,
    metadata JSON TEXT
);
CREATE INDEX idx_attachments_message ON attachments(message_id);

-- Source records line by line; filled only with --raw-events (ADR 0011).
CREATE TABLE raw_events (
    id TEXT NOT NULL PRIMARY KEY,
    source_id TEXT NOT NULL REFERENCES sources(id),
    source_native_conversation_id TEXT,
    raw_path TEXT,
    line_number INTEGER,
    payload JSON TEXT NOT NULL,
    ingested_at TIMESTAMP TEXT NOT NULL DEFAULT (strftime('%Y-%m-%d %H:%M:%f', 'now') || '000Z') CHECK (ingested_at IS NULL OR ingested_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9] [0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z')
);
CREATE INDEX idx_raw_source_conv ON raw_events(source_id, source_native_conversation_id);

-- Reserved; empty.
CREATE TABLE message_embeddings (
    message_id TEXT NOT NULL REFERENCES messages(id),
    model TEXT NOT NULL,
    vector BLOB,
    created_at TIMESTAMP TEXT NOT NULL DEFAULT (strftime('%Y-%m-%d %H:%M:%f', 'now') || '000Z') CHECK (created_at IS NULL OR created_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9] [0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'),
    PRIMARY KEY (message_id, model)
);

-- Classifier labels (ADR 0007), replayed from the .labels sidecar.
CREATE TABLE label_runs (
    id TEXT NOT NULL PRIMARY KEY,
    pack TEXT NOT NULL,
    pack_version TEXT NOT NULL,
    backend TEXT NOT NULL,
    model TEXT,
    started_at TIMESTAMP TEXT NOT NULL DEFAULT (strftime('%Y-%m-%d %H:%M:%f', 'now') || '000Z') CHECK (started_at IS NULL OR started_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9] [0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'),
    finished_at TIMESTAMP TEXT CHECK (finished_at IS NULL OR finished_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9] [0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'),
    targets INTEGER NOT NULL DEFAULT 0,
    failures INTEGER NOT NULL DEFAULT 0,
    input_tokens INTEGER NOT NULL DEFAULT 0,
    redaction_version TEXT
);

CREATE TABLE labels (
    pack TEXT NOT NULL,
    target_kind TEXT NOT NULL,        -- tool_call | message | conversation
    target_id TEXT NOT NULL,          -- content_blocks.id | messages.id | conversations.id
    question TEXT NOT NULL,
    answer_type TEXT NOT NULL,        -- noul | choice | score
    value REAL,
    choice TEXT,
    confidence REAL,
    probabilities JSON TEXT,
    pack_version TEXT NOT NULL,
    model TEXT,
    run_id TEXT,
    created_at TIMESTAMP TEXT NOT NULL DEFAULT (strftime('%Y-%m-%d %H:%M:%f', 'now') || '000Z') CHECK (created_at IS NULL OR created_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9] [0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'),
    target_fingerprint TEXT,
    PRIMARY KEY (pack, target_id, question)
);
CREATE INDEX idx_labels_target ON labels(target_id);
CREATE INDEX idx_labels_pack_question ON labels(pack, question);

-- Index of the observation log (ADR 0005), which is the source of truth.
CREATE TABLE observations (
    device_id TEXT NOT NULL,
    device_seq INTEGER NOT NULL,
    source_id TEXT NOT NULL,
    scope TEXT NOT NULL,
    locator TEXT NOT NULL,            -- source-native conversation id
    kind TEXT NOT NULL,               -- append | snapshot | tombstone
    byte_offset INTEGER NOT NULL,
    length INTEGER NOT NULL,
    content_sha256 TEXT,
    observed_at TIMESTAMP TEXT CHECK (observed_at IS NULL OR observed_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9] [0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'),
    path TEXT,
    project_hint TEXT,
    legacy BOOLEAN NOT NULL DEFAULT false,
    segment TEXT NOT NULL,            -- relative to the log root
    position INTEGER NOT NULL,        -- byte offset of the record in the segment
    redacted BOOLEAN DEFAULT false,
    PRIMARY KEY (device_id, device_seq)
);
CREATE INDEX idx_observations_key ON observations(source_id, scope, locator);

CREATE TABLE indexed_segments (
    segment TEXT NOT NULL PRIMARY KEY
) WITHOUT ROWID;

-- What this device last logged for each conversation.
CREATE TABLE collector_state (
    source_id TEXT NOT NULL,
    scope TEXT NOT NULL,
    locator TEXT NOT NULL,
    length INTEGER NOT NULL,
    content_sha256 TEXT NOT NULL,
    mtime REAL,
    version TEXT,
    tail_state TEXT,                  -- hashes only (ADR 0013)
    PRIMARY KEY (source_id, scope, locator)
);

CREATE TABLE divergences (
    conversation_id TEXT NOT NULL,
    fork_after TEXT,
    branch_message TEXT NOT NULL,
    devices JSON TEXT NOT NULL,
    PRIMARY KEY (conversation_id, branch_message)
);

-- Archive redaction overlay (ADR 0008), mirrored from the .redactions sidecar.
-- A run is listed in redaction_runs once it has been applied to stored rows.
CREATE TABLE redaction_runs (
    run_id TEXT NOT NULL PRIMARY KEY,
    created_at TIMESTAMP TEXT NOT NULL CHECK (created_at IS NULL OR created_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9] [0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'),
    redaction_version TEXT NOT NULL,
    records INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE redactions (
    run_id TEXT NOT NULL,
    target_kind TEXT NOT NULL,        -- content_blocks.text | content_blocks.payload | raw_events.payload | conversations.title
    target_id TEXT NOT NULL,
    input_sha256 TEXT NOT NULL,       -- hash of the text the spans were found in
    spans JSON TEXT NOT NULL,
    created_at TIMESTAMP TEXT NOT NULL CHECK (created_at IS NULL OR created_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9] [0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z'),
    PRIMARY KEY (run_id, target_kind, target_id)
);
CREATE INDEX idx_redactions_target ON redactions(target_kind, target_id);

-- Git and check evidence from transcripts (ADR 0012), replaced per
-- conversation during projection.
CREATE TABLE evidence_state (
    conversation_id TEXT NOT NULL PRIMARY KEY,
    extractor_version TEXT NOT NULL
) WITHOUT ROWID;

CREATE TABLE git_evidence (
    id TEXT NOT NULL PRIMARY KEY,
    conversation_id TEXT NOT NULL,
    block_id TEXT,
    kind TEXT NOT NULL,               -- start | commit | push | pull_request
    basis TEXT NOT NULL,              -- harness_field | commit_banner | command_output | commit_command
    commit_sha TEXT,
    branch TEXT,
    repo TEXT,
    pr_number INTEGER,
    pr_action TEXT,
    observed_at TIMESTAMP TEXT CHECK (observed_at IS NULL OR observed_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9] [0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z')
);
CREATE INDEX idx_git_evidence_conversation ON git_evidence(conversation_id);

CREATE TABLE check_runs (
    call_id TEXT NOT NULL PRIMARY KEY,
    conversation_id TEXT NOT NULL,
    result_id TEXT,
    runner TEXT NOT NULL,             -- go_test | pytest | cargo_test | ...
    status TEXT NOT NULL,             -- passed | failed | unknown
    basis TEXT,                       -- runner_summary | exit_status
    exit_code INTEGER,
    exit_masked BOOLEAN NOT NULL,
    tests_passed INTEGER,
    tests_failed INTEGER,
    observed_at TIMESTAMP TEXT CHECK (observed_at IS NULL OR observed_at GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9] [0-9][0-9]:[0-9][0-9]:[0-9][0-9].[0-9][0-9][0-9][0-9][0-9][0-9]Z')
);
CREATE INDEX idx_check_runs_conversation ON check_runs(conversation_id);

CREATE TABLE pending_projections (
    source_id TEXT NOT NULL,
    scope TEXT NOT NULL,
    locator TEXT NOT NULL,
    PRIMARY KEY (source_id, scope, locator)
) WITHOUT ROWID;
