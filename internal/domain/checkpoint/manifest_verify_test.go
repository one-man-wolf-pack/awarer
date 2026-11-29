package checkpoint

import (
	"errors"
	"strings"
	"testing"

	"awarer/internal/domain/worktree"
	"awarer/internal/infra/blake3hash"
	"awarer/internal/scantest"
)

var errInjectedRead = errors.New("injected terminal read failure")

// thenErr yields every record of its inner cursor and then ends with err instead of a
// clean end of stream: the final row arrives complete, and only the terminal state is a
// failure.
type thenErr struct {
	worktree.ManifestCursor
	err error
}

func (c *thenErr) Err() error { return c.err }

func verifierEntries(t *testing.T, aContent string) []worktree.Entry {
	t.Helper()
	h := blake3hash.New()
	var out []worktree.Entry
	for _, f := range []struct{ path, content string }{{"a.txt", aContent}, {"b.txt", "b-bytes"}} {
		digest, err := h.HashReader(strings.NewReader(f.content))
		if err != nil {
			t.Fatal(err)
		}
		e, err := worktree.NewRegularEntry(relPath(t, f.path), digest, worktree.StorageBlob,
			worktree.StatSignature{Size: int64(len(f.content)), MtimeNs: 1, Mode: 0o644}, worktree.TraversalInfo{})
		if err != nil {
			t.Fatalf("entry %s: %v", f.path, err)
		}
		out = append(out, e)
	}
	return out
}

// verifiedHeader is the header a publisher would write for entries: its derived facts
// come from an independent reduction of the same records.
func verifiedHeader(t *testing.T, entries []worktree.Entry) CheckpointHeader {
	t.Helper()
	red, err := worktree.ReduceCursor(blake3hash.New(), scantest.CanonicalCursor(entries, nil))
	if err != nil {
		t.Fatalf("ReduceCursor: %v", err)
	}
	return CheckpointHeader{ID: mustID(t), TreeHash: red.Hash, Stats: StatsFromReduced(red.Stats), RecordCount: red.Count}
}

func drainVerified(t *testing.T, h CheckpointHeader, inner worktree.ManifestCursor) (int, error) {
	t.Helper()
	cur, err := VerifiedManifest(h, blake3hash.New(), inner)
	if err != nil {
		t.Fatalf("VerifiedManifest: %v", err)
	}
	defer func() { _ = cur.Close() }()
	n := 0
	for cur.Next() {
		n++
	}
	return n, cur.Err()
}

func TestVerifiedManifestCertifiesAnIntactManifest(t *testing.T) {
	entries := verifierEntries(t, "a-bytes")
	n, err := drainVerified(t, verifiedHeader(t, entries), scantest.CanonicalCursor(entries, nil))
	if err != nil || n != len(entries) {
		t.Fatalf("intact drain = %d records, err %v; want %d, nil", n, err, len(entries))
	}
}

// A same-shaped digest substitution keeps the record count and every per-kind stat, so
// only the published tree identity can reject it.
func TestVerifiedManifestRejectsSubstitutedDigestWithUnchangedCount(t *testing.T) {
	h := verifiedHeader(t, verifierEntries(t, "a-bytes"))
	substituted := verifierEntries(t, "z-bytes")
	red, err := worktree.ReduceCursor(blake3hash.New(), scantest.CanonicalCursor(substituted, nil))
	if err != nil {
		t.Fatal(err)
	}
	if red.Count != h.RecordCount || StatsFromReduced(red.Stats) != h.Stats {
		t.Fatalf("fixture must keep count and stats: got %d %+v, header %d %+v", red.Count, red.Stats, h.RecordCount, h.Stats)
	}

	n, err := drainVerified(t, h, scantest.CanonicalCursor(substituted, nil))
	if !errors.Is(err, ErrCorruptStore) || !strings.Contains(err.Error(), "tree hash") {
		t.Fatalf("substituted drain err = %v, want an ErrCorruptStore tree-hash mismatch", err)
	}
	if n != len(substituted) {
		t.Fatalf("records pass through while streaming: got %d, want %d", n, len(substituted))
	}
}

// Every row is intact and would reduce to the header's identity, yet the read ended in
// a failure: the drain must report that failure, never certify the manifest.
func TestVerifiedManifestKeepsTerminalReadFailureAfterCompleteRows(t *testing.T) {
	entries := verifierEntries(t, "a-bytes")
	inner := &thenErr{ManifestCursor: scantest.CanonicalCursor(entries, nil), err: errInjectedRead}
	n, err := drainVerified(t, verifiedHeader(t, entries), inner)
	if !errors.Is(err, errInjectedRead) {
		t.Fatalf("drain err = %v, want the terminal read failure", err)
	}
	if n != len(entries) {
		t.Fatalf("drained %d records before the failure, want %d", n, len(entries))
	}
}
