package diff_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	appdiff "awarer/internal/app/diff"
	"awarer/internal/domain/blob"
	"awarer/internal/domain/checkpoint"
	"awarer/internal/domain/compare"
	"awarer/internal/domain/config"
	"awarer/internal/domain/hashing"
	"awarer/internal/domain/worktree"
)

// diffTextLimit mirrors the text engine's per-side size limit (difftext.maxDiffBytes).
const diffTextLimit = 4 << 20

// textPayload is n bytes of newline-separated valid text.
func textPayload(n int, seed byte) []byte {
	line := []byte("text line ")
	line = append(line, 'a'+seed%26, '\n')
	return bytes.Repeat(line, n/len(line)+1)[:n]
}

// binaryPayload is n bytes whose classification prefix holds a NUL.
func binaryPayload(n int, seed byte) []byte {
	b := bytes.Repeat([]byte{seed, 0, 0xff, 0x10}, n/4+1)[:n]
	return b
}

// diffPair stores two single-file checkpoints and returns the drained diff between
// them (or the drain error).
func diffPair(t *testing.T, f fixture, oldPath string, oldData []byte, newPath string, newData []byte) ([]appdiff.FileDiff, error) {
	t.Helper()
	base := time.Unix(1_700_000_000, 0).UTC()
	f.putCheckpoint(t, 0x11, base, oldPath, f.writeBlob(t, oldData), worktree.StorageBlob, 0o644)
	f.putCheckpoint(t, 0x22, base.Add(time.Hour), newPath, f.writeBlob(t, newData), worktree.StorageBlob, 0o644)
	sr, err := appdiff.New(f.res).Stream(context.Background(), appdiff.Request{
		Range: mustRange(t, "@-2..@-1"), Context: 3, Algorithm: config.DiffHistogram, DetectRenames: false,
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	defer func() { _ = sr.Close() }()
	return drainDiffStream(sr)
}

// TestDiffBoundedClassificationsUnchanged proves eligible text, large binary and
// oversize nonbinary content keep their classifications, including binary winning
// over a side that is also past the text limit, and one-sided added/deleted content.
func TestDiffBoundedClassificationsUnchanged(t *testing.T) {
	big := diffTextLimit + 1<<20
	cases := []struct {
		name       string
		old, new   []byte
		oneSided   bool
		want       appdiff.Availability
		wantReason string
	}{
		{"text", textPayload(4096, 1), textPayload(4100, 2), false, appdiff.Text, ""},
		{"text-at-limit", textPayload(diffTextLimit, 1), append(textPayload(diffTextLimit-1, 1), 'X'), false, appdiff.Text, ""},
		{"large-binary", binaryPayload(big, 1), binaryPayload(big, 2), false, appdiff.Binary, "binary content changed"},
		{"oversize-text", textPayload(big, 1), textPayload(big, 2), false, appdiff.Unavailable, "diff too large"},
		{"oversize-old-small-text-new", textPayload(big, 1), textPayload(100, 2), false, appdiff.Unavailable, "diff too large"},
		{"oversize-text-old-binary-new", textPayload(big, 1), binaryPayload(100, 2), false, appdiff.Binary, "binary content changed"},
		{"binary-old-oversize-text-new", binaryPayload(100, 1), textPayload(big, 2), false, appdiff.Binary, "binary content changed"},
		{"added-text", textPayload(10, 1), textPayload(4096, 2), true, appdiff.Text, ""},
		{"added-large-binary", textPayload(10, 1), binaryPayload(big, 2), true, appdiff.Binary, "binary content changed"},
		{"added-oversize-text", textPayload(10, 1), textPayload(big, 2), true, appdiff.Unavailable, "diff too large"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			newPath := "f.dat"
			oldPath := "f.dat"
			if tc.oneSided {
				oldPath = "a-other.dat"
			}
			files, err := diffPair(t, f, oldPath, tc.old, newPath, tc.new)
			if err != nil {
				t.Fatalf("diff: %v", err)
			}
			var fd appdiff.FileDiff
			for _, x := range files {
				if x.Change.PrimaryPath().String() == newPath {
					fd = x
				}
			}
			wantStatus := compare.Modified
			if tc.oneSided {
				wantStatus = compare.Added
				if len(files) != 2 {
					t.Fatalf("want a delete and an add, got %d files", len(files))
				}
			}
			if fd.Change.Status != wantStatus || !fd.Change.ContentDiffAvailable {
				t.Fatalf("change = %+v, want eligible %v", fd.Change, wantStatus)
			}
			if fd.Availability != tc.want || fd.Reason != tc.wantReason {
				t.Fatalf("availability = %v %q, want %v %q", fd.Availability, fd.Reason, tc.want, tc.wantReason)
			}
			if tc.want == appdiff.Text && fd.Hunks == "" {
				t.Fatal("text diff rendered no hunks")
			}
		})
	}
}

// corruptBlobTail flips one byte near the end of data's stored blob, past the binary
// classification prefix, keeping its length.
func corruptBlobTail(t *testing.T, f fixture, h hashing.ContentHash) {
	t.Helper()
	bp, err := blob.PathFor(h)
	if err != nil {
		t.Fatalf("PathFor: %v", err)
	}
	p := filepath.Join(f.layout.BlobsDir(), filepath.FromSlash(bp.Rel()))
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read blob: %v", err)
	}
	data[len(data)-2] ^= 0x5a
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatalf("chmod blob: %v", err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatalf("write blob: %v", err)
	}
}

// TestDiffFallbackStillVerifiesWholeStoredContent proves a binary or oversize
// fallback is no shortcut around integrity: corruption after the classification
// prefix, on either side, still fails the diff as corrupt stored content rather than
// returning a binary or "too large" answer, and a missing large blob still fails.
func TestDiffFallbackStillVerifiesWholeStoredContent(t *testing.T) {
	big := diffTextLimit + 1<<20
	cases := []struct {
		name           string
		old, new       []byte
		corruptNewSide bool
	}{
		{"binary-old-tail", binaryPayload(big, 1), binaryPayload(big, 2), false},
		{"binary-new-tail", binaryPayload(big, 1), binaryPayload(big, 2), true},
		{"oversize-old-tail", textPayload(big, 1), textPayload(big, 2), false},
		{"oversize-new-tail", textPayload(big, 1), textPayload(big, 2), true},
		{"new-tail-after-binary-old", binaryPayload(100, 1), textPayload(big, 2), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			base := time.Unix(1_700_000_000, 0).UTC()
			oh := f.writeBlob(t, tc.old)
			nh := f.writeBlob(t, tc.new)
			f.putCheckpoint(t, 0x11, base, "f.dat", oh, worktree.StorageBlob, 0o644)
			f.putCheckpoint(t, 0x22, base.Add(time.Hour), "f.dat", nh, worktree.StorageBlob, 0o644)
			if tc.corruptNewSide {
				corruptBlobTail(t, f, nh)
			} else {
				corruptBlobTail(t, f, oh)
			}
			sr, err := appdiff.New(f.res).Stream(context.Background(), appdiff.Request{Range: mustRange(t, "@-2..@-1"), Context: 3, Algorithm: config.DiffHistogram})
			if err != nil {
				t.Fatalf("Stream: %v", err)
			}
			defer func() { _ = sr.Close() }()
			files, err := drainDiffStream(sr)
			if !errors.Is(err, blob.ErrCorruptBlob) {
				t.Fatalf("want ErrCorruptBlob, got err=%v files=%+v", err, files)
			}
			if len(files) != 0 {
				t.Fatalf("a corrupt side produced a file diff: %+v", files)
			}
		})
	}

	t.Run("missing-large-blob", func(t *testing.T) {
		f := newFixture(t)
		base := time.Unix(1_700_000_000, 0).UTC()
		oh := f.writeBlob(t, binaryPayload(big, 1))
		nh := f.hashOf(t, binaryPayload(big, 2)) // never stored
		f.putCheckpoint(t, 0x11, base, "f.dat", oh, worktree.StorageBlob, 0o644)
		f.putCheckpoint(t, 0x22, base.Add(time.Hour), "f.dat", nh, worktree.StorageBlob, 0o644)
		sr, err := appdiff.New(f.res).Stream(context.Background(), appdiff.Request{Range: mustRange(t, "@-2..@-1"), Context: 3, Algorithm: config.DiffHistogram})
		if err != nil {
			t.Fatalf("Stream: %v", err)
		}
		defer func() { _ = sr.Close() }()
		if _, err := drainDiffStream(sr); !errors.Is(err, checkpoint.ErrCorruptStore) {
			t.Fatalf("want ErrCorruptStore, got %v", err)
		}
	})
}

// allocatedDuring reports the bytes allocated while fn runs.
func allocatedDuring(fn func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// TestDiffFallbackAllocationDoesNotGrowWithPayload is the allocation witness for
// bounded retention: rendering a binary or oversize change allocates about the same
// whether the payload is a few or many times the text limit, while the full bytes are
// still read (the corruption test above proves they are verified). Reading whole
// payloads would allocate at least the payload size on each side. No timing or RSS
// threshold is implied; the margin only separates "constant" from "proportional".
func TestDiffFallbackAllocationDoesNotGrowWithPayload(t *testing.T) {
	if testing.Short() {
		t.Skip("writes tens of MiB of disposable blobs")
	}
	small, large := diffTextLimit+1<<20, 4*diffTextLimit
	for _, kind := range []struct {
		name    string
		payload func(int, byte) []byte
		want    appdiff.Availability
	}{
		{"binary", binaryPayload, appdiff.Binary},
		{"oversize-text", textPayload, appdiff.Unavailable},
	} {
		t.Run(kind.name, func(t *testing.T) {
			measure := func(n int) uint64 {
				f := newFixture(t)
				base := time.Unix(1_700_000_000, 0).UTC()
				f.putCheckpoint(t, 0x11, base, "f.dat", f.writeBlob(t, kind.payload(n, 1)), worktree.StorageBlob, 0o644)
				f.putCheckpoint(t, 0x22, base.Add(time.Hour), "f.dat", f.writeBlob(t, kind.payload(n, 2)), worktree.StorageBlob, 0o644)
				sr, err := appdiff.New(f.res).Stream(context.Background(), appdiff.Request{Range: mustRange(t, "@-2..@-1"), Context: 3, Algorithm: config.DiffHistogram})
				if err != nil {
					t.Fatalf("Stream: %v", err)
				}
				defer func() { _ = sr.Close() }()
				var files []appdiff.FileDiff
				var derr error
				alloc := allocatedDuring(func() { files, derr = drainDiffStream(sr) })
				if derr != nil || len(files) != 1 || files[0].Availability != kind.want {
					t.Fatalf("diff of %d bytes: err=%v files=%+v", n, derr, files)
				}
				return alloc
			}
			a, b := measure(small), measure(large)
			// Each side of the large case is 3 text limits bigger than the small one, so
			// whole-payload retention would add well over 2*3*limit bytes.
			if b > a+diffTextLimit/2 {
				t.Fatalf("allocation grew with payload: %d bytes at %d, %d bytes at %d", a, small, b, large)
			}
			if b >= uint64(large) {
				t.Fatalf("rendering one %d-byte side allocated %d bytes", large, b)
			}
			t.Logf("allocated %d bytes at %d, %d bytes at %d", a, small, b, large)
		})
	}
}
