package project

import (
	"encoding/hex"
	"hash"

	"github.com/brandonbosch/chatstrata/v2/internal/model"
	"github.com/brandonbosch/chatstrata/v2/internal/obslog"
	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

// latestSnapshots returns, for a source that is logged as whole snapshots,
// each device's latest snapshot sequence number. A device's newer snapshot
// replaces everything it logged before (an edited or rewound session drops
// rows), so only different devices' files are compared as versions. Sequence
// numbers are per-device logical clocks, not wall clocks. It returns nil for
// append-only sources, whose observations build on each other.
func latestSnapshots(src model.Source, all []store.IndexedObservation) map[string]uint64 {
	if src.AppendOnly() {
		return nil
	}
	latest := map[string]uint64{}
	for _, o := range all {
		if !o.Legacy && o.Kind == obslog.Snapshot && o.Seq >= latest[o.Device] {
			latest[o.Device] = o.Seq
		}
	}
	return latest
}

// deviceFile rebuilds one device's version of a snapshot source's file: its
// latest snapshot plus the bytes logged since (ADR 0013). Observations are
// applied in sequence order.
type deviceFile struct {
	content []byte
	hash    hash.Hash
	last    *store.IndexedObservation // the newest observation applied
}

// apply adds an observation. An append whose Base isn't the content so far
// belongs after an observation that hasn't arrived yet, so it is left out;
// the conversation is projected again when the missing one is indexed.
func (f *deviceFile) apply(o *store.IndexedObservation, rec *obslog.Observation) {
	if o.Kind == obslog.Snapshot {
		f.hash.Reset()
		f.content = rec.Content
	} else {
		if o.Offset != int64(len(f.content)) || rec.Base != hex.EncodeToString(f.hash.Sum(nil)) {
			return
		}
		f.content = append(f.content, rec.Content...)
	}
	_, _ = f.hash.Write(rec.Content)
	f.last = o
}
