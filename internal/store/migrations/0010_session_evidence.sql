-- chatstrata schema v10: git and check evidence from transcripts (ADR 0012).
--
-- These rows record what a transcript shows, not what a repository confirms.
-- They are derived during projection and replaced as a whole per conversation,
-- so rebuild recreates them from the observation log. There are no foreign
-- keys, because an update deletes and rewrites the messages they point to.
CREATE TABLE IF NOT EXISTS evidence_state (
    conversation_id VARCHAR PRIMARY KEY,
    extractor_version VARCHAR NOT NULL
);

CREATE TABLE IF NOT EXISTS git_evidence (
    id VARCHAR PRIMARY KEY,           -- deterministic
    conversation_id VARCHAR NOT NULL,
    block_id VARCHAR,                 -- content_blocks.id of the tool_use; NULL for session-level fields
    kind VARCHAR NOT NULL,            -- start | commit | push | pull_request
    basis VARCHAR NOT NULL,           -- harness_field | commit_banner | command_output | commit_command
    commit_sha VARCHAR,               -- as recorded, possibly abbreviated; NULL for commit_command
    branch VARCHAR,
    repo VARCHAR,                     -- normalized host/owner/name
    pr_number INTEGER,
    pr_action VARCHAR,                -- created | merged | edited | ...
    observed_at TIMESTAMPTZ
);

CREATE TABLE IF NOT EXISTS check_runs (
    call_id VARCHAR PRIMARY KEY,      -- content_blocks.id of the tool_use
    conversation_id VARCHAR NOT NULL,
    result_id VARCHAR,                -- content_blocks.id of the tool_result
    runner VARCHAR NOT NULL,          -- go_test | pytest | cargo_test | ...
    status VARCHAR NOT NULL,          -- passed | failed | unknown
    basis VARCHAR,                    -- runner_summary | exit_status; NULL when unknown
    exit_code INTEGER,
    exit_masked BOOLEAN NOT NULL,     -- the exit status may be another command's
    tests_passed INTEGER,
    tests_failed INTEGER,
    observed_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_git_evidence_conversation ON git_evidence(conversation_id);
CREATE INDEX IF NOT EXISTS idx_check_runs_conversation ON check_runs(conversation_id);
