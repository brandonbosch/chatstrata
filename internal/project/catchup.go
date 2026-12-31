package project

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/brandonbosch/chatstrata/v2/internal/label"
	"github.com/brandonbosch/chatstrata/v2/internal/obslog"
	"github.com/brandonbosch/chatstrata/v2/internal/redactions"
	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

// Stats counts what a catch-up did.
type Stats struct {
	Segments int
	Stored   int
	Removed  int
	Unported int
	Failed   int
	// Redacted counts projection rows changed by the archive overlay.
	Redacted int
	// Labels counts classifier label rows replayed from chatstrata-go.labels/.
	Labels int
}

const progressEvery = 5 * time.Second

// HasPending reports whether CatchUp has work: a segment in the log that hasn't
// been indexed yet, or a conversation an earlier run indexed but didn't
// finish projecting.
func (p *Projector) HasPending(ctx context.Context) (bool, error) {
	if n, err := p.Store.CountPendingProjections(ctx); err != nil || n > 0 {
		return n > 0, err
	}
	indexed, err := p.Store.IndexedSegments(ctx)
	if err != nil {
		return false, err
	}
	devices, err := p.Log.Devices()
	if err != nil {
		return false, err
	}
	for _, device := range devices {
		segs, err := p.Log.Segments(device)
		if err != nil {
			return false, err
		}
		for _, seg := range segs {
			if _, ok := indexed[seg.Path]; !ok {
				return true, nil
			}
		}
	}
	return false, nil
}

// CatchUp indexes every segment the archive hasn't seen yet, from any device,
// and re-projects the conversations they touch. It is how the archive
// recovers from a crash between writing the log and updating the
// projection, and how segments from other devices are applied. Conversations
// an earlier run left unfinished are projected too, and one that fails stays
// pending for the next run (ADR 0014).
//
// With ownState set it also recomputes this device's collector state from the
// log, which a freshly rebuilt archive needs so the collector doesn't log
// every file again.
func (p *Projector) CatchUp(ctx context.Context, ownState bool, errs io.Writer) (Stats, error) {
	var stats Stats
	devices, err := p.Log.Devices()
	if err != nil {
		return stats, err
	}
	// Redact what is already stored before projecting more; Ingest redacts
	// what it writes from the same records.
	before := p.Store.Redacted
	applied, err := redactions.Apply(ctx, p.Store, p.redactionsDir())
	if err != nil {
		return stats, fmt.Errorf("apply archive redactions: %w", err)
	}
	stats.Redacted = applied.Applied
	indexed, err := p.Store.IndexedSegments(ctx)
	if err != nil {
		return stats, err
	}
	for _, device := range devices {
		segs, err := p.Log.Segments(device)
		if err != nil {
			return stats, err
		}
		for _, seg := range segs {
			if _, done := indexed[seg.Path]; done {
				continue
			}
			var rows []store.IndexedObservation
			err = p.Log.ReadSegment(seg.Path, false, func(o *obslog.Observation, loc obslog.Location) error {
				if o.Device != device {
					return fmt.Errorf("%s holds an observation from device %s", seg.Path, o.Device)
				}
				if o.Space != p.Log.Identity.Space {
					return fmt.Errorf("%s belongs to a different space", seg.Path)
				}
				rows = append(rows, store.IndexedObservation{Observation: *o, Location: loc})
				return nil
			})
			if errors.Is(err, obslog.ErrCorrupt) && !ownState {
				// Leave the segment unindexed and carry on, so it is retried
				// next time and reported until then. A rebuild must not
				// replace a good archive with one missing content, so it stops.
				stats.Failed++
				_, _ = fmt.Fprintf(errs, "  ! skipped damaged segment: %s\n", err)
				continue
			}
			if err != nil {
				return stats, err
			}
			if err := p.Store.IndexSegment(ctx, seg.Path, rows); err != nil {
				return stats, err
			}
			indexed[seg.Path] = struct{}{}
			stats.Segments++
		}
	}

	affected, err := p.Store.PendingProjections(ctx)
	if err != nil {
		return stats, fmt.Errorf("list pending conversations: %w", err)
	}
	reported := time.Now()
	for i, key := range affected {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		if p.Progress != nil && time.Since(reported) >= progressEvery {
			p.Progress(i, len(affected))
			reported = time.Now()
		}
		outcome, err := p.projectPending(ctx, key, ownState)
		if errors.Is(err, errOwnState) {
			return stats, err
		}
		if err != nil {
			stats.Failed++
			_, _ = fmt.Fprintf(errs, "  ! failed to project %s %s: %s\n", key.Source, key.Locator, err)
			continue
		}
		switch outcome {
		case Stored:
			stats.Stored++
		case Removed:
			stats.Removed++
		case Unported:
			stats.Unported++
		}
	}
	stats.Redacted += p.Store.Redacted - before

	// Labels name rows that projection creates, so they replay after it.
	replayed, err := label.Replay(ctx, p.Store, p.labelsDir(), ownState)
	if err != nil {
		return stats, fmt.Errorf("replay classifier labels: %w", err)
	}
	stats.Labels = replayed.Applied
	return stats, nil
}

var errOwnState = errors.New("recompute collector state")

// projectPending projects one pending conversation and clears its mark in the
// same transaction.
func (p *Projector) projectPending(ctx context.Context, key obslog.Key, ownState bool) (outcome Outcome, err error) {
	if ownState {
		if err := p.recomputeOwnState(ctx, key); err != nil {
			return Unchanged, fmt.Errorf("%w of %s %s: %w", errOwnState, key.Source, key.Locator, err)
		}
	}
	redacted := p.Store.Redacted
	err = p.Store.Atomic(ctx, func() error {
		if outcome, err = p.Project(ctx, key); err != nil {
			return err
		}
		return p.Store.ClearPendingProjections(ctx, []obslog.Key{key})
	})
	if err != nil {
		// Rolled back: nothing was redacted, and a source registered inside
		// the transaction is gone.
		p.Store.Redacted = redacted
		p.registered = nil
	}
	return outcome, err
}

func (p *Projector) redactionsDir() string {
	if p.RedactionsDir != "" {
		return p.RedactionsDir
	}
	if p.Store == nil {
		return ""
	}
	return redactions.Dir(p.Store.Path)
}

func (p *Projector) labelsDir() string {
	if p.LabelsDir != "" {
		return p.LabelsDir
	}
	if p.Store == nil {
		return ""
	}
	return label.Dir(p.Store.Path)
}

// recomputeOwnState replays this device's own observations of a conversation
// to find what it last logged.
func (p *Projector) recomputeOwnState(ctx context.Context, key obslog.Key) error {
	all, err := p.Store.ObservationsFor(ctx, key)
	if err != nil {
		return err
	}
	var content []byte
	own := false
	for _, o := range all {
		if o.Device != p.Log.Identity.Device || o.Kind == obslog.Tombstone || o.Legacy {
			continue
		}
		rec, err := p.Log.ReadAt(o.Location)
		if err != nil {
			return err
		}
		own = true
		switch {
		case o.Kind == obslog.Snapshot:
			content = rec.Content
		case o.Offset <= int64(len(content)):
			content = append(content[:o.Offset:o.Offset], rec.Content...)
		}
	}
	if !own {
		return nil
	}
	sum := sha256.Sum256(content)
	return p.Store.SetCollectorState(ctx, key, store.CollectorState{
		Length: int64(len(content)),
		SHA256: hex.EncodeToString(sum[:]),
	})
}
