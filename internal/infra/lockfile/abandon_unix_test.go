//go:build !windows

package lockfile

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// TestAbandonKeepsAReleaseFailureBesideWhyItGaveUp gives up a token lease whose
// removal the read-only lock directory refuses. The error must still be the reason
// for giving up — a timeout stays a timeout — and carry the release failure as its
// own part, not fold it into that reason or drop it. A release that succeeds leaves
// the reason alone.
func TestAbandonKeepsAReleaseFailureBesideWhyItGaveUp(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory write permission, so the release would not fail")
	}
	root := t.TempDir()
	locksDir := filepath.Join(root, "locks")
	if err := os.Mkdir(locksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	lease := func(name string) *Lease {
		if err := os.WriteFile(filepath.Join(locksDir, name), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
		return &Lease{root: root, locksDir: locksDir, name: name, state: LeaseAcquired}
	}
	gaveUp := fmt.Errorf("waiting for writers: %w", ErrLockTimeout)

	if err := abandon(gaveUp, lease("released.lock")); err != gaveUp {
		t.Fatalf("abandon with a successful release = %v, want the reason unchanged", err)
	}

	held := lease(CollectorLockName)
	if err := os.Chmod(locksDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locksDir, 0o755) })
	err := abandon(gaveUp, held)
	var ab *AbandonError
	if !errors.As(err, &ab) {
		t.Fatalf("abandon with a failed release = %v, want an AbandonError", err)
	}
	if ab.Err != gaveUp || ab.Release == nil || !errors.Is(err, ErrLockTimeout) {
		t.Fatalf("AbandonError = {Err: %v, Release: %v}, want the timeout and the release failure", ab.Err, ab.Release)
	}
	if _, serr := os.Lstat(filepath.Join(locksDir, CollectorLockName)); serr != nil {
		t.Errorf("the unreleased lock is gone (%v), so the failure claimed is not real", serr)
	}

	// An interrupted wait abandons the same way: the interruption stays the reason —
	// never a timeout — and the release failure stays beside it.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	interrupted := waitStopped(ctx, "lockfile: doctor-repair waiting for writers")
	err = abandon(interrupted, held)
	ab = nil
	if !errors.As(err, &ab) || ab.Release == nil {
		t.Fatalf("interrupted abandon with a failed release = %v, want an AbandonError", err)
	}
	if !errors.Is(ab.Err, context.Canceled) || errors.Is(err, ErrLockTimeout) {
		t.Fatalf("AbandonError.Err = %v, want the interruption and no timeout", ab.Err)
	}
}
