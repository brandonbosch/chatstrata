-- chatstrata schema v9: resumable collection of redacted files (ADR 0013).
--
-- Redacting a whole transcript again on every change is slow and holds the
-- file in memory. This derived cache lets the collector check that the bytes
-- it already logged are unchanged and redact only the new lines. It holds
-- hashes, never content. NULL means the whole file is read once more.
ALTER TABLE collector_state ADD COLUMN IF NOT EXISTS tail_state VARCHAR;
