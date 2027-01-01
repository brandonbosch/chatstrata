package redactions

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

// ApplyStats counts what applying the new runs of an overlay did.
type ApplyStats struct {
	Runs int // run files in the sidecar
	store.RedactionStats
}

// Apply adds the runs the archive doesn't have yet and redacts the stored
// values they name. Runs already applied aren't read again, so a large overlay
// costs nothing on each catch-up.
func Apply(ctx context.Context, s *store.Store, dir string) (ApplyStats, error) {
	var stats ApplyStats
	paths, err := runPaths(dir)
	if err != nil || len(paths) == 0 {
		return stats, err
	}
	stats.Runs = len(paths)
	applied, err := s.RedactionRuns(ctx)
	if err != nil {
		return stats, err
	}
	for _, path := range paths {
		if applied[strings.TrimSuffix(filepath.Base(path), runSuffix)] {
			continue
		}
		run, err := readRun(path)
		if err != nil {
			return stats, err
		}
		if applied[run.Header.RunID] {
			continue
		}
		records := make([]store.Redaction, len(run.Records))
		for i, r := range run.Records {
			records[i] = store.Redaction{Kind: string(r.TargetKind), ID: r.TargetID, InputSHA256: r.InputSHA256, Spans: r.Spans}
		}
		added, err := s.AddRedactionRun(ctx, store.RedactionRun{
			ID: run.Header.RunID, CreatedAt: run.Header.CreatedAt,
			Version: run.Header.RedactionVersion, Records: records,
		})
		if err != nil {
			return stats, err
		}
		stats.Add(added)
		applied[run.Header.RunID] = true
	}
	return stats, nil
}
