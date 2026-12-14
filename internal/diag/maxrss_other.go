//go:build !unix

package diag

// maxRSS is unavailable on this platform; the rest of the snapshot still
// reports the Go heap.
func maxRSS() uint64 { return 0 }
