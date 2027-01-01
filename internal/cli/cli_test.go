package cli

import (
	"bytes"
	"context"
	"flag"
	"io"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/brandonbosch/chatstrata/v2/internal/sqldialect"
)

func TestParseAllowsInterspersedFlags(t *testing.T) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	db := fs.String("db", "", "")
	inc := fs.Bool("incremental", false, "")
	pos, err := parse(fs, []string{"claude_code", "--db", "x.sqlite", "--incremental"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(pos, []string{"claude_code"}) || *db != "x.sqlite" || !*inc {
		t.Errorf("got pos=%v db=%q inc=%v", pos, *db, *inc)
	}

	fs = flag.NewFlagSet("t", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	pos, err = parse(fs, []string{"--", "--not-a-flag", "x"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(pos, []string{"--not-a-flag", "x"}) {
		t.Errorf("after --: got %v", pos)
	}
}

func TestValidateReadOnly(t *testing.T) {
	allowed := []string{
		"SELECT 1",
		"  with x as (select 1) select * from x;",
		"-- comment\nSELECT 1",
		"DESCRIBE messages",
		"SELECT(1)",
		"SELECT 'a; -- not a comment /* either */' AS text; -- trailing comment",
		"SELECT 'it''s a semicolon; value'",
		"/* outer /* nested */ comment */ SELECT 1",
		"PRAGMA table_info('messages')",
	}
	for _, q := range allowed {
		if _, err := sqldialect.Translate(q); err != nil {
			t.Errorf("%q rejected: %v", q, err)
		}
	}
	rejected := []string{
		"",
		"-- only a comment",
		"DELETE FROM messages",
		"/* sneaky */ drop table messages",
		"SELECT 1; DROP TABLE messages",
		"install fts",
		"CALL checkpoint()",
		"PRAGMA enable_profiling",
		"PRAGMA enable_external_access = true",
		"SELECT 1; /* comment */ SELECT 2",
		"SELECT 'unterminated",
		"/* unterminated",
		"SELECT $tag$unterminated",
	}
	for _, q := range rejected {
		if _, err := sqldialect.Translate(q); err == nil {
			t.Errorf("%q accepted", q)
		}
	}
}

func TestFormatValueMatchesPython(t *testing.T) {
	cases := []struct {
		in   any
		want string
	}{
		{nil, ""},
		{1.0, "1.0"},
		{0.5, "0.5"},
		{1e16, "1e+16"},
		{1.5e-5, "1.5e-05"},
		{123456789.0, "123456789.0"},
		{int64(3), "3"},
		{true, "True"},
		{"text", "text"},
	}
	for _, c := range cases {
		if got := formatValue(c.in); got != c.want {
			t.Errorf("formatValue(%#v) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestQueryOnMissingArchive(t *testing.T) {
	var stdout, stderr bytes.Buffer
	db := filepath.Join(t.TempDir(), "missing.sqlite")
	code := Run(context.Background(), []string{"stats", "--db", db}, &stdout, &stderr)
	if code != 0 || !strings.Contains(stdout.String(), "No archive at") {
		t.Errorf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestUnknownSourceIsExplained(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"ingest", "chatgpt", "--db", filepath.Join(t.TempDir(), "a.sqlite")}, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "Unknown source: chatgpt") {
		t.Errorf("code=%d stderr=%q", code, stderr.String())
	}
}
