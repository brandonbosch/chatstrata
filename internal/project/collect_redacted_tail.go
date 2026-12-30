package project

import (
	"bytes"
	"crypto/sha256"
	"encoding"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"

	"github.com/brandonbosch/chatstrata/v2/internal/model"
	"github.com/brandonbosch/chatstrata/v2/internal/obslog"
	"github.com/brandonbosch/chatstrata/v2/internal/redact"
	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

// tailState is what lets a redacted file be collected from its tail (ADR
// 0013). The logged bytes differ from the file's, so the collector needs the
// hash of the file as it was read, and a resumable hash of what was logged.
type tailState struct {
	Policy string `json:"policy"` // tailPolicy when the prefix was redacted
	Raw    string `json:"raw_sha256"`
	Logged []byte `json:"logged_hash"` // marshaled SHA-256 state
}

// tailPolicy identifies everything that decides how a file is redacted. When
// it changes, the already logged part must be redacted again too.
func tailPolicy(e *redact.Engine, h model.Handle) string {
	return sha256Hex([]byte(e.Version() + "\x00" + h.Project + "\x00" + h.Path))
}

func newTailState(policy string, raw, logged []byte) string {
	if len(raw) != len(logged) {
		return "" // offsets in the file and the log must agree
	}
	h := sha256.New()
	_, _ = h.Write(logged)
	return encodeTailState(policy, sha256Hex(raw), h)
}

// encodeTailState returns "" if the state can't be encoded: the collector
// then reads the whole file next time, which is always correct.
func encodeTailState(policy, raw string, logged hash.Hash) string {
	m, ok := logged.(encoding.BinaryMarshaler)
	if !ok {
		return ""
	}
	state, err := m.MarshalBinary()
	if err != nil {
		return ""
	}
	b, err := json.Marshal(tailState{Policy: policy, Raw: raw, Logged: state})
	if err != nil {
		return ""
	}
	return string(b)
}

func resumeHash(state []byte) (hash.Hash, error) {
	h := sha256.New()
	u, ok := h.(encoding.BinaryUnmarshaler)
	if !ok {
		return nil, fmt.Errorf("resume hash: %T is not resumable", h)
	}
	if err := u.UnmarshalBinary(state); err != nil {
		return nil, fmt.Errorf("resume hash: %w", err)
	}
	return h, nil
}

func cloneHash(h hash.Hash) (hash.Hash, error) {
	m, ok := h.(encoding.BinaryMarshaler)
	if !ok {
		return nil, fmt.Errorf("copy hash: %T is not resumable", h)
	}
	state, err := m.MarshalBinary()
	if err != nil {
		return nil, fmt.Errorf("copy hash: %w", err)
	}
	return resumeHash(state)
}

// redactedTail redacts and logs only the lines a file gained. ok is false when
// the whole file must be read and redacted: nothing is known about it, the
// policy changed, its logged part was rewritten, or the new part isn't JSONL,
// which is the only format where lines can be redacted independently.
func redactedTail(src model.Source, h model.Handle, key obslog.Key, prev store.CollectorState, mtime float64, redactor *redact.Engine, policy string) (collected, bool) {
	var st tailState
	if redactor == nil || prev.Tail == "" || json.Unmarshal([]byte(prev.Tail), &st) != nil || st.Policy != policy {
		return collected{}, false
	}
	logged, err := resumeHash(st.Logged)
	if err != nil || hex.EncodeToString(logged.Sum(nil)) != prev.SHA256 {
		return collected{}, false
	}
	c := collected{key: key, path: h.Path}
	tail, raw, ok, err := readTail(h.Path, prev.Length, st.Raw)
	if err != nil {
		c.err = err
		return c, true
	}
	if !ok || !jsonLines(tail) {
		return collected{}, false
	}
	scope := redact.Scope{Project: h.Project, Path: h.Path}
	var out [3]string
	for i, text := range []string{string(tail), h.Path, h.Project} {
		if out[i], c.err = redactPreserving(redactor, scope, text); c.err != nil {
			return c, true
		}
	}
	if len(out[0]) != len(tail) {
		return collected{}, false // offsets in the file and the log must agree
	}
	if !src.AppendOnly() {
		if c.before, c.err = resumeHash(st.Logged); c.err != nil {
			return c, true
		}
	}
	_, _ = raw.Write(tail)
	_, _ = logged.Write([]byte(out[0]))
	c.state = store.CollectorState{
		Length: prev.Length + int64(len(tail)),
		SHA256: hex.EncodeToString(logged.Sum(nil)),
		Mtime:  &mtime, Version: h.Version,
		Tail: encodeTailState(policy, hex.EncodeToString(raw.Sum(nil)), logged),
	}
	if len(tail) > 0 {
		c.obs = &obslog.Observation{
			Source: key.Source, Scope: key.Scope, Locator: key.Locator,
			Path: out[1], ProjectHint: out[2], Redacted: true,
			Kind: obslog.Append, Offset: prev.Length, Content: []byte(out[0]),
		}
	}
	return c, true
}

func jsonLines(data []byte) bool {
	for line := range bytes.Lines(data) {
		if line = bytes.TrimSpace(line); len(line) > 0 && !json.Valid(line) {
			return false
		}
	}
	return true
}
