// Package evidence extracts what a transcript recorded about git, without
// access to any repository (ADR 0012). Rows are candidates: a hash printed by
// a commit command may name an older commit, or not be a commit at all.
// Confirming them against a clone is a separate, explicit step.
package evidence

import (
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/brandonbosch/chatstrata/v2/internal/model"
)

// Version identifies the extraction rules. Change it whenever the same
// conversation would produce different rows, so doctor can report archives
// that need a rebuild.
const Version = "1"

// KindCommit marks a row about a commit.
const KindCommit = "commit"

// The basis says how a row was found, strongest first.
const (
	// BasisBanner is git's own "[branch hash]" line in a commit's output.
	BasisBanner = "commit_banner"
	// BasisOutput is any other hash printed by a command that ran git commit.
	BasisOutput = "command_output"
	// BasisCommand is the git commit call itself, recorded without a hash.
	BasisCommand = "commit_command"
)

// Git is one row of git evidence. Message and Block locate the tool call it
// came from within the conversation; the caller turns them into a block ID.
type Git struct {
	Message, Block int
	Kind, Basis    string
	CommitSHA      string // as printed, possibly abbreviated; empty for BasisCommand
	Branch         string // empty when unknown or detached
	ObservedAt     *time.Time
}

// wordStart is a word boundary that also holds after an escaped line break or
// tab. Harnesses store scripts and output as string literals, where the "n" of
// a literal \n would otherwise join the word after it.
const wordStart = `(?:\b|\\[nrt])`

const optionValue = `(?:"[^"]*"|'[^']*'|[^\s"'])+`

var (
	// commitCommand finds "git commit", allowing options between the words
	// (git -C dir -c key=value commit) but not commit-tree or commit-graph.
	commitCommand = regexp.MustCompile(
		wordStart + `git(?:\s+(?:-[cC]\s+` + optionValue + `|--?[A-Za-z][\w-]*(?:=` + optionValue + `)?))*\s+commit(?:$|[^\w-])`)
	// banner is the first line git commit prints: "[main 1a2b3c4] Subject",
	// "[main (root-commit) 1a2b3c4] ..." or "[detached HEAD 1a2b3c4] ...".
	banner = regexp.MustCompile(`\[(detached HEAD|[^\s\[\]]{1,200})(?: \(root-commit\))? ([0-9a-f]{7,40})\]`)
	// hash accepts all-digit values: some real abbreviated hashes are.
	hash = regexp.MustCompile(wordStart + `([0-9a-f]{7,40})\b`)
)

// fileTools write or edit files. Text they carry may mention git commit
// without running it. Unknown tools are searched, so that a new harness's
// shell tool isn't silently missed.
var fileTools = map[string]bool{
	"write": true, "write_file": true, "create_file": true, "edit": true,
	"multiedit": true, "notebookedit": true, "patch": true, "apply_patch": true,
}

// Commits returns the git commit evidence in a conversation, in transcript
// order. It does not modify conv. Results are matched to the latest call with
// the same tool use ID.
func Commits(conv *model.Conversation) []Git {
	type call struct {
		row  int // index of the call's BasisCommand row
		seen map[string]int
	}
	var rows []Git
	open := map[string]*call{}
	for i := range conv.Messages {
		m := &conv.Messages[i]
		for j := range m.Blocks {
			b := &m.Blocks[j]
			switch b.Type {
			case model.BlockToolUse:
				if b.ToolUseID != nil {
					delete(open, *b.ToolUseID)
				}
				if !runsCommit(b) {
					continue
				}
				rows = append(rows, Git{Message: i, Block: j, Kind: KindCommit, Basis: BasisCommand, ObservedAt: m.CreatedAt})
				if b.ToolUseID != nil {
					open[*b.ToolUseID] = &call{row: len(rows) - 1, seen: map[string]int{}}
				}
			case model.BlockToolResult:
				if b.ToolUseID == nil || open[*b.ToolUseID] == nil {
					continue
				}
				c := open[*b.ToolUseID]
				for _, found := range hashes(resultText(b)) {
					if at, dup := c.seen[found.CommitSHA]; dup {
						if found.Basis == BasisBanner {
							rows[at].Basis, rows[at].Branch = found.Basis, found.Branch
						}
						continue
					}
					row := rows[c.row]
					row.Basis, row.CommitSHA, row.Branch = found.Basis, found.CommitSHA, found.Branch
					c.seen[row.CommitSHA] = len(rows)
					rows = append(rows, row)
				}
			}
		}
	}
	return rows
}

func runsCommit(b *model.Block) bool {
	if b.ToolName != nil && fileTools[strings.ToLower(*b.ToolName)] {
		return false
	}
	found := false
	walkStrings(b.Payload, func(s string) {
		found = found || strings.Contains(s, "commit") && commitCommand.MatchString(s)
	})
	return found
}

// hashes returns each distinct hash in a command's output, preferring the
// banner when one names it.
func hashes(text string) []Git {
	branches := map[string]string{}
	for _, m := range banner.FindAllStringSubmatch(text, -1) {
		if _, dup := branches[m[2]]; dup {
			continue
		}
		if m[1] == "detached HEAD" {
			m[1] = ""
		}
		branches[m[2]] = m[1]
	}
	var out []Git
	seen := map[string]bool{}
	for _, m := range hash.FindAllStringSubmatch(text, -1) {
		h := m[1]
		if seen[h] {
			continue
		}
		seen[h] = true
		row := Git{CommitSHA: h, Basis: BasisOutput}
		if branch, ok := branches[h]; ok {
			row.Basis, row.Branch = BasisBanner, branch
		}
		out = append(out, row)
	}
	return out
}

// resultText is a tool result's text, or the strings of its payload for
// results that carry only structured data.
func resultText(b *model.Block) string {
	if b.Text != nil {
		return *b.Text
	}
	var parts []string
	walkStrings(b.Payload, func(s string) { parts = append(parts, s) })
	return strings.Join(parts, "\n")
}

// walkStrings visits every string value in decoded JSON, in key order.
func walkStrings(v any, visit func(string)) {
	switch v := v.(type) {
	case string:
		visit(v)
	case []any:
		for _, e := range v {
			walkStrings(e, visit)
		}
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			walkStrings(v[k], visit)
		}
	}
}
