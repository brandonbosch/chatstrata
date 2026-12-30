package devsync

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"

	"github.com/brandonbosch/chatstrata/v2/internal/obslog"
)

// One unusable segment must not hold back the segments after it.
func TestSyncContinuesPastARejectedSegment(t *testing.T) {
	key, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	local, err := obslog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	remote, err := obslog.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	remote.Identity.Space = local.Identity.Space
	served := map[string][]byte{}
	for i := range 3 {
		locs, err := remote.Append([]*obslog.Observation{{Source: "s", Locator: "a", Kind: obslog.Snapshot, Content: []byte("x")}})
		if err != nil {
			t.Fatal(err)
		}
		plain, err := os.ReadFile(filepath.Join(remote.Root, locs[0].Segment))
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			plain[len(plain)-1] ^= 0xff
		}
		var buf bytes.Buffer
		w, err := age.Encrypt(&buf, key.Recipient())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(plain); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		served["/segments/"+string(rune('1'+i))] = buf.Bytes()
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for suffix, body := range served {
			if strings.HasSuffix(r.URL.Path, suffix) {
				_, _ = w.Write(body)
				return
			}
		}
		if strings.HasSuffix(r.URL.Path, "/segments") {
			_ = json.NewEncoder(w).Encode(map[string]any{"segments": []uint64{1, 2, 3}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"devices": []RemoteDevice{{Device: remote.Identity.Device}}})
	}))
	defer srv.Close()

	res, err := NewClient(&Space{ID: local.Identity.Space, Key: key, Relay: srv.URL}).Sync(context.Background(), local)
	if err == nil || !strings.Contains(err.Error(), "segment 2 of device") {
		t.Errorf("err = %v, want segment 2 reported", err)
	}
	if segs, _ := local.Segments(remote.Identity.Device); res.Downloaded != 2 || len(segs) != 2 {
		t.Errorf("downloaded %d, stored %d; want the two good segments", res.Downloaded, len(segs))
	}
}
