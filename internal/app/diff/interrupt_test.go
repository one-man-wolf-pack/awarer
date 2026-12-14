package diff_test

import (
	"context"
	"errors"
	"testing"
	"time"

	appdiff "awarer/internal/app/diff"
	"awarer/internal/app/state"
	"awarer/internal/domain/blob"
	"awarer/internal/domain/config"
	"awarer/internal/domain/worktree"
)

// cancellingSink cancels its context on the first write, so the cancellation lands
// while a content read is in progress.
type cancellingSink struct {
	cancel context.CancelFunc
	n      int
}

func (s *cancellingSink) Write(p []byte) (int, error) {
	s.cancel()
	s.n += len(p)
	return len(p), nil
}

// TestStoredContentReadStopsOnCancellation proves a blob read cancelled mid-stream
// stops at a read boundary and reports the cancellation, not a corrupt blob or a
// storage failure.
func TestStoredContentReadStopsOnCancellation(t *testing.T) {
	f := newFixture(t)
	base := time.Unix(1_700_000_000, 0).UTC()
	payload := binaryPayload(diffTextLimit+1<<20, 1)
	h := f.writeBlob(t, payload)
	f.putCheckpoint(t, 0x11, base, "f.dat", h, worktree.StorageBlob, 0o644)
	f.putCheckpoint(t, 0x22, base.Add(time.Hour), "f.dat", h, worktree.StorageBlob, 0o644)
	left, right, err := f.res.ResolveRange(context.Background(), mustRange(t, "@-2..@-1"), state.NowContext{})
	if err != nil {
		t.Fatalf("ResolveRange: %v", err)
	}
	defer func() { _ = left.Close(); _ = right.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sink := &cancellingSink{cancel: cancel}
	err = left.ReadContent(ctx, rel(t, "f.dat"), h, sink)
	if !errors.Is(err, context.Canceled) || errors.Is(err, blob.ErrCorruptBlob) {
		t.Fatalf("cancelled read: err = %v, want context.Canceled only", err)
	}
	if sink.n == 0 || sink.n >= len(payload) {
		t.Fatalf("cancelled read streamed %d of %d bytes, want it to stop mid-content", sink.n, len(payload))
	}
}

// TestDiffStreamStopsOnCancellationAfterBufferedPairing proves the diff cursor over a
// rename-buffered comparison honours a cancellation that arrives after the stream
// opened: before any file is rendered, and after a file was emitted but before the
// stream completes. Neither ends as a clean, complete diff.
func TestDiffStreamStopsOnCancellationAfterBufferedPairing(t *testing.T) {
	for _, emitFirst := range []bool{false, true} {
		f := newFixture(t)
		base := time.Unix(1_700_000_000, 0).UTC()
		f.putCheckpoint(t, 0x11, base, "f.txt", f.writeBlob(t, textPayload(4096, 1)), worktree.StorageBlob, 0o644)
		f.putCheckpoint(t, 0x22, base.Add(time.Hour), "f.txt", f.writeBlob(t, textPayload(4096, 2)), worktree.StorageBlob, 0o644)
		ctx, cancel := context.WithCancel(context.Background())
		sr, err := appdiff.New(f.res).Stream(ctx, appdiff.Request{
			Range: mustRange(t, "@-2..@-1"), Context: 3, Algorithm: config.DiffHistogram, DetectRenames: true,
		})
		if err != nil {
			t.Fatalf("Stream: %v", err)
		}
		if !sr.RenameDetection.Applied {
			t.Fatalf("want the buffered rename stage, got %+v", sr.RenameDetection)
		}
		if emitFirst {
			if !sr.Files.Next() || sr.Files.FileDiff().Availability != appdiff.Text {
				t.Fatalf("first file: err=%v", sr.Files.Err())
			}
		}
		cancel()
		if sr.Files.Next() {
			t.Fatalf("emitFirst=%v: a file was emitted after cancellation: %+v", emitFirst, sr.Files.FileDiff())
		}
		if !errors.Is(sr.Files.Err(), context.Canceled) {
			t.Fatalf("emitFirst=%v: err = %v, want context.Canceled", emitFirst, sr.Files.Err())
		}
		_ = sr.Close()
	}
}
