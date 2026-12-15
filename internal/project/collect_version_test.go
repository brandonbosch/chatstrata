package project

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/brandonbosch/chatstrata/v2/internal/model"
	"github.com/brandonbosch/chatstrata/v2/internal/obslog"
	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

type versionSource struct{}

func (versionSource) Name() string        { return "versioned" }
func (versionSource) DisplayName() string { return "Versioned" }
func (versionSource) Version() string     { return "1" }
func (versionSource) Discover(string) ([]model.Handle, error) {
	return nil, nil
}
func (versionSource) Parse(model.Handle, []byte) (*model.Conversation, error) {
	return &model.Conversation{}, nil
}
func (versionSource) AppendOnly() bool { return false }

func TestCollectSkipsMatchingVersionWithoutLoading(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := store.Open(ctx, filepath.Join(dir, "a.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	l, err := obslog.Open(filepath.Join(dir, "a.log"))
	if err != nil {
		t.Fatal(err)
	}
	p := &Projector{Store: s, Log: l}
	src := versionSource{}

	shared := filepath.Join(dir, "shared.db")
	if err := os.WriteFile(shared, []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	loads := 0
	content := []byte("first bytes")
	handle := func(version string) model.Handle {
		return model.Handle{
			SourceNativeID: "s1", Path: shared, Version: version,
			Load: func() ([]byte, error) { loads++; return content, nil },
		}
	}
	collect := func(version string) CollectResult {
		t.Helper()
		res, err := p.Collect(ctx, src, []model.Handle{handle(version)}, true, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	if res := collect("v1"); res.Logged != 1 || loads != 1 {
		t.Fatalf("first collect: logged=%d loads=%d, want 1/1", res.Logged, loads)
	}
	if res := collect("v1"); res.Logged != 0 || loads != 1 {
		t.Fatalf("matching version: logged=%d loads=%d, want 0/1", res.Logged, loads)
	}
	if res := collect("v2"); res.Logged != 0 || loads != 2 {
		t.Fatalf("new version, same bytes: logged=%d loads=%d, want 0/2", res.Logged, loads)
	}
	if res := collect("v2"); res.Logged != 0 || loads != 2 {
		t.Fatalf("v2 after refresh: logged=%d loads=%d, want 0/2", res.Logged, loads)
	}
	content = []byte("first bytes plus more")
	if res := collect("v3"); res.Logged != 1 || loads != 3 {
		t.Fatalf("new version and bytes: logged=%d loads=%d, want 1/3", res.Logged, loads)
	}

	states, err := s.CollectorStates(ctx, src.Name())
	if err != nil {
		t.Fatal(err)
	}
	if st := states[obslog.Key{Source: src.Name(), Locator: "s1"}]; st.Version != "v3" {
		t.Fatalf("stored version = %q, want v3", st.Version)
	}
}
