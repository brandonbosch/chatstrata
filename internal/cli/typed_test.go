package cli

import (
	"strings"
	"testing"

	"github.com/brandonbosch/chatstrata/v2/internal/catalog"
)

// get_schema's condition for typed text keeps prompts and drops what the
// harness inserted under the user's role.
func TestTypedTextCondition(t *testing.T) {
	db := synthetic(t, map[string][]string{"alpha": {
		"fix the build", "<system-reminder>x</system-reminder>", "[Request interrupted by user]",
		"# AGENTS.md instructions for /x", "This session is being continued from before", "what does <T> mean?",
	}})
	out := callText(t, connectMCP(t, db), "query", map[string]any{"sql": "SELECT cb.text FROM content_blocks cb JOIN messages m ON m.id = cb.message_id WHERE " + catalog.TypedText + " ORDER BY m.sequence_index"})
	if !strings.Contains(out, `"fix the build"`) || !strings.Contains(out, "what does") || !strings.Contains(out, `"row_count":2`) {
		t.Error(out)
	}
}
