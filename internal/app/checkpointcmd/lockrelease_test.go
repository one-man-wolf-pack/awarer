package checkpointcmd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"awarer/internal/app/lockrelease"
	"awarer/internal/domain/blob"
	"awarer/internal/domain/checkpoint"
	"awarer/internal/domain/config"
)

// failingRelease is a LockAcquirer whose release reports releaseErr. It counts both
// calls so a witness can tell a release that was attempted from one that was skipped.
type failingRelease struct {
	releaseErr         error
	acquired, released int
}

func (f *failingRelease) Acquire() (func() error, error) {
	f.acquired++
	return func() error { f.released++; return f.releaseErr }, nil
}

var errCheckpointRelease = errors.New("checkpoint presence release failed")

// lockedService rebuilds the harness's service with locks as its presence acquirer;
// every other dependency stays the harness's production wiring.
func (h *harness) lockedService(locks LockAcquirer) *Service {
	deps := h.deps
	deps.Locks = locks
	return New(deps)
}

// TestReleaseFailureIsReportedWithThePublishedCheckpoint witnesses that a checkpoint
// that published, then failed to release its presence lock, returns the published
// header together with an error that is only the release failure: the checkpoint is
// readable from the repository and is not rolled back.
func TestReleaseFailureIsReportedWithThePublishedCheckpoint(t *testing.T) {
	h := setup(t)
	h.writeFile(t, "calc.go", "package calc")
	locks := &failingRelease{releaseErr: errCheckpointRelease}

	res, err := h.lockedService(locks).Run(context.Background(), Request{Project: h.project, Config: defaultsStoring(), CommandCwd: h.root})
	released, primary := lockrelease.Split(err)
	if err == nil || primary != nil {
		t.Fatalf("err = %v (primary %v), want only the release failure", err, primary)
	}
	if len(released) != 1 || !errors.Is(released[0], errCheckpointRelease) {
		t.Fatalf("released = %v, want exactly the presence release failure", released)
	}
	if locks.acquired != 1 || locks.released != 1 {
		t.Errorf("acquired %d, released %d; want one of each", locks.acquired, locks.released)
	}
	if res.Header.ID == (checkpoint.CheckpointID{}) {
		t.Fatal("the published checkpoint's id was discarded with the release failure")
	}
	if _, err := h.checkpoints.Header(res.Header.ID); err != nil {
		t.Fatalf("published checkpoint unreadable after the release failure: %v", err)
	}
	if res.BlobsWritten != 1 {
		t.Errorf("BlobsWritten = %d, want 1", res.BlobsWritten)
	}
}

// TestReleaseFailureKeepsTheCheckpointsOwnFailureDistinct witnesses that when the
// checkpoint itself fails (a missing blob whose source bytes changed under fast trust,
// the abort TestMissingBlobChangedBytesAborts provokes) and the release also fails,
// Split returns the operation's hash mismatch intact beside the release failure.
func TestReleaseFailureKeepsTheCheckpointsOwnFailureDistinct(t *testing.T) {
	h := setup(t)
	h.writeFile(t, "a.txt", "original")
	apath := filepath.Join(h.root, "a.txt")
	info, err := os.Stat(apath)
	if err != nil {
		t.Fatal(err)
	}
	mtime := info.ModTime()
	cfg := defaultsStoring()
	cfg.Hashing.TrustMode = config.TrustFast
	first := h.run(t, Request{Config: cfg})
	content := h.loaded(t, first.Header.ID).entries[0].Content
	if err := os.Remove(blobPath(t, h.root, content)); err != nil {
		t.Fatalf("removing blob: %v", err)
	}
	if err := os.WriteFile(apath, []byte("modified"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(apath, mtime, mtime); err != nil {
		t.Fatal(err)
	}

	locks := &failingRelease{releaseErr: errCheckpointRelease}
	_, err = h.lockedService(locks).Run(context.Background(), Request{Project: h.project, Config: cfg, CommandCwd: h.root})
	released, primary := lockrelease.Split(err)
	if !errors.Is(primary, blob.ErrHashMismatch) {
		t.Fatalf("primary = %v, want the checkpoint's own ErrHashMismatch", primary)
	}
	if len(released) != 1 || !errors.Is(released[0], errCheckpointRelease) {
		t.Fatalf("released = %v, want the presence release failure", released)
	}
	if locks.released != 1 {
		t.Errorf("release called %d times, want 1", locks.released)
	}
}
