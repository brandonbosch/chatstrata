-- chatstrata schema v8: source version tokens (ADR 0010).
--
-- A shared store (SQLite database) can change without its main file's mtime
-- changing, and its sessions aren't one file per conversation. A cheap
-- source-supplied version lets the collector skip serializing unchanged
-- sessions. NULL/empty for file-per-conversation sources, which use mtime.
ALTER TABLE collector_state ADD COLUMN IF NOT EXISTS version VARCHAR;
