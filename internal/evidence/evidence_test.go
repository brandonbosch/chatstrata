package evidence

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/brandonbosch/chatstrata/v2/internal/model"
)

func call(id, tool, command string) model.Block {
	return model.Block{Type: model.BlockToolUse, ToolUseID: &id, ToolName: &tool,
		Payload: map[string]any{"input": map[string]any{"command": command}}}
}

func result(id, text string) model.Block {
	return model.Block{Type: model.BlockToolResult, ToolUseID: &id, Text: &text}
}

func conversation(blocks ...model.Block) *model.Conversation {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	conv := &model.Conversation{SourceNativeID: "s"}
	for _, b := range blocks {
		conv.Messages = append(conv.Messages, model.Message{CreatedAt: &at, Blocks: []model.Block{b}})
	}
	return conv
}

// brief renders rows as "message basis sha branch" for comparison.
func brief(rows []Git) []string {
	var out []string
	for _, r := range rows {
		out = append(out, strings.TrimSpace(strings.Join([]string{string(rune('0' + r.Message)), r.Basis, r.CommitSHA, r.Branch}, " ")))
	}
	return out
}

func TestCommits(t *testing.T) {
	const commit = "git commit -m 'Add parser'"
	cases := []struct {
		name string
		conv *model.Conversation
		want []string
	}{
		{"banner", conversation(call("a", "Bash", commit), result("a", "[main 1a2b3c4] Add parser\n 1 file changed")),
			[]string{"0 commit_command", "0 commit_banner 1a2b3c4 main"}},
		{"root commit", conversation(call("a", "Bash", commit), result("a", "[main (root-commit) 1a2b3c4] Add parser")),
			[]string{"0 commit_command", "0 commit_banner 1a2b3c4 main"}},
		{"detached head has no branch", conversation(call("a", "Bash", commit), result("a", "[detached HEAD 1a2b3c4] Add parser")),
			[]string{"0 commit_command", "0 commit_banner 1a2b3c4"}},
		{"all-digit hash", conversation(call("a", "Bash", commit+" -q && git log -1 --oneline"), result("a", "1234567 Add parser")),
			[]string{"0 commit_command", "0 command_output 1234567"}},
		{"quiet commit", conversation(call("a", "Bash", "git commit -qm 'Add parser'"), result("a", "")),
			[]string{"0 commit_command"}},
		{"call without a result", conversation(call("a", "Bash", commit)),
			[]string{"0 commit_command"}},
		{"banner wins over a repeated hash", conversation(call("a", "Bash", commit), result("a", "1a2b3c4 old line\n[main 1a2b3c4] Add parser\n1a2b3c4")),
			[]string{"0 commit_command", "0 commit_banner 1a2b3c4 main"}},
		{"banner in a second result of the call", conversation(call("a", "exec", commit), result("a", "1a2b3c4"), result("a", "[main 1a2b3c4] Add parser")),
			[]string{"0 commit_command", "0 commit_banner 1a2b3c4 main"}},
		{"results follow the latest call with an id",
			conversation(call("a", "Bash", commit), result("a", "aaaaaaa"), call("a", "Bash", "git status"), result("a", "bbbbbbb")),
			[]string{"0 commit_command", "0 command_output aaaaaaa"}},
		{"other commands", conversation(call("a", "Bash", "git log"), result("a", "1a2b3c4 Add parser")), nil},
		{"file contents that mention it", conversation(call("a", "Write", commit), result("a", "1a2b3c4")), nil},
		{"escaped line breaks", conversation(call("a", "exec", `run("git add .\ngit commit -qm x")`), result("a", `{"output":"ok\n1a2b3c4 x\n"}`)),
			[]string{"0 commit_command", "0 command_output 1a2b3c4"}},
		{"code sent to a script tool", conversation(call("a", "exec", `await tools.exec_command({cmd:"git commit -m \"Add parser\""})`), result("a", "[main 1a2b3c4] Add parser")),
			[]string{"0 commit_command", "0 commit_banner 1a2b3c4 main"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := brief(Commits(c.conv)); !reflect.DeepEqual(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestCommitCommand(t *testing.T) {
	for s, want := range map[string]bool{
		"git commit":                           true,
		"cd x && git -C /tmp/a commit --amend": true,
		`git -c user.name="A B" commit -m x`:   true,
		`git -c user.name=\"A B\" commit -m x`: true,
		"git --no-pager -c a=b commit":         true,
		"git --git-dir=/x/.git commit":         true,
		"git commit-tree HEAD^{tree}":          false,
		"git commit-graph write":               false,
		"git log --grep commit":                false,
		"git config commit.gpgsign false":      false,
		"legit commit":                         false,
		"git status; echo ready to commit":     false,
	} {
		if got := commitCommand.MatchString(s); got != want {
			t.Errorf("%q = %v, want %v", s, got, want)
		}
	}
}

// The content hash is computed from the conversation, so extraction must
// leave it alone; it also keeps the message text out of the rows.
func TestCommitsLeavesConversationAlone(t *testing.T) {
	build := func() *model.Conversation {
		return conversation(call("a", "Bash", "git commit -m 'Private subject'"), result("a", "[main 1a2b3c4] Private subject"))
	}
	conv := build()
	rows := Commits(conv)
	if !reflect.DeepEqual(conv, build()) {
		t.Error("extraction changed the conversation")
	}
	for _, r := range rows {
		if strings.Contains(r.Branch+r.CommitSHA, "Private") {
			t.Errorf("row carries message text: %+v", r)
		}
		if r.ObservedAt == nil || !r.ObservedAt.Equal(*conv.Messages[0].CreatedAt) {
			t.Errorf("observed at %v, want the call's time", r.ObservedAt)
		}
	}
}
