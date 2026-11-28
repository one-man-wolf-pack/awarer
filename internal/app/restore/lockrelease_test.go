package restore

import (
	"context"
	"errors"
	"testing"

	"awarer/internal/app/lockrelease"
	domrestore "awarer/internal/domain/restore"
)

// failingRelease is a LockAcquirer whose acquisition fails with acquireErr or whose
// release reports releaseErr. It counts both calls so a witness can tell a release
// that was attempted from one that was skipped.
type failingRelease struct {
	acquireErr, releaseErr error
	acquired, released     int
}

func (f *failingRelease) Acquire() (func() error, error) {
	f.acquired++
	if f.acquireErr != nil {
		return nil, f.acquireErr
	}
	return func() error { f.released++; return f.releaseErr }, nil
}

var (
	errExclusiveRelease = errors.New("restore exclusive release failed")
	errPresenceRelease  = errors.New("restore presence release failed")
	errPresenceAcquire  = errors.New("restore presence acquisition failed")
)

func (h *harness) applyErr(ctx context.Context, refTok string, sel domrestore.Selection) (Result, error) {
	return h.svc.Run(ctx, Request{Project: h.project, Config: h.cfg, Ref: h.ref(refTok), Selection: sel, Apply: true})
}

// TestApplyReleaseFailuresAreReportedWithTheCommittedRestore witnesses that a
// committed restore whose two lock releases both fail still reports its applied
// outcome and recovery reference, carries both release failures and no failure of its
// own, attempted both releases, and left the worktree restored.
func TestApplyReleaseFailuresAreReportedWithTheCommittedRestore(t *testing.T) {
	h := setup(t)
	h.write("a.txt", "one")
	id := h.checkpointNow(h.cfg)
	h.write("a.txt", "one changed")
	exclusive := &failingRelease{releaseErr: errExclusiveRelease}
	presence := &failingRelease{releaseErr: errPresenceRelease}
	h.svc.deps.Exclusive, h.svc.deps.Presence = exclusive, presence

	res, err := h.applyErr(context.Background(), id.String(), h.selection("a.txt"))
	released, primary := lockrelease.Split(err)
	if err == nil || primary != nil {
		t.Fatalf("err = %v (primary %v), want only the release failures", err, primary)
	}
	if len(released) != 2 {
		t.Fatalf("released = %v, want both release failures", released)
	}
	// Releases run in reverse acquisition order: presence first, then exclusive.
	if !errors.Is(released[0], errPresenceRelease) || !errors.Is(released[1], errExclusiveRelease) {
		t.Errorf("released = %v, want presence then exclusive", released)
	}
	if exclusive.released != 1 || presence.released != 1 {
		t.Errorf("exclusive released %d, presence released %d; want each once", exclusive.released, presence.released)
	}
	if got := res.Result.Outcome(); got != domrestore.OutcomeApplied {
		t.Fatalf("outcome = %s, want applied", got)
	}
	if res.RecoveryRef == "" {
		t.Fatal("the committed restore's recovery reference was discarded")
	}
	if got := h.read("a.txt"); got != "one" {
		t.Errorf("a.txt = %q, want the restored bytes", got)
	}
	if got := h.recoveryRecords(t); got != 1 {
		t.Errorf("%d recovery observation(s), want the committed one kept", got)
	}
}

// TestApplyReleaseFailureKeepsTheRestoresOwnFailureDistinct witnesses that a restore
// that fails on its own (cancelled after publishing its recovery observation, as
// TestCancellationAfterTheRecoveryObservationLeavesNoRecord provokes) and whose
// release also fails returns the cancellation intact as the primary beside the
// release failure.
func TestApplyReleaseFailureKeepsTheRestoresOwnFailureDistinct(t *testing.T) {
	h := setup(t)
	h.write("a.txt", "one")
	id := h.checkpointNow(h.cfg)
	h.write("a.txt", "one changed")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	exclusive := &failingRelease{releaseErr: errExclusiveRelease}
	h.svc.deps.Exclusive = exclusive
	h.svc.deps.Recovery = &afterPublishHook{inner: h.recov, after: cancel}

	_, err := h.applyErr(ctx, id.String(), h.selection("a.txt"))
	released, primary := lockrelease.Split(err)
	if !errors.Is(primary, context.Canceled) {
		t.Fatalf("primary = %v, want context.Canceled", primary)
	}
	if errors.Is(primary, errExclusiveRelease) {
		t.Errorf("primary %v also carries the release failure", primary)
	}
	if len(released) != 1 || !errors.Is(released[0], errExclusiveRelease) {
		t.Fatalf("released = %v, want the exclusive release failure", released)
	}
	if exclusive.released != 1 {
		t.Errorf("exclusive released %d times, want 1", exclusive.released)
	}
	if got := h.read("a.txt"); got != "one changed" {
		t.Errorf("a cancelled apply wrote %q", got)
	}
}

// TestPresenceAcquisitionFailureStillReleasesTheExclusiveLock witnesses that when the
// exclusive lock is held and the presence acquisition fails, the exclusive lock is
// still released and its release failure is joined to the acquisition failure, which
// stays the primary. Nothing is restored.
func TestPresenceAcquisitionFailureStillReleasesTheExclusiveLock(t *testing.T) {
	h := setup(t)
	h.write("a.txt", "one")
	id := h.checkpointNow(h.cfg)
	h.write("a.txt", "one changed")
	exclusive := &failingRelease{releaseErr: errExclusiveRelease}
	presence := &failingRelease{acquireErr: errPresenceAcquire}
	h.svc.deps.Exclusive, h.svc.deps.Presence = exclusive, presence

	_, err := h.applyErr(context.Background(), id.String(), h.selection("a.txt"))
	released, primary := lockrelease.Split(err)
	if !errors.Is(primary, errPresenceAcquire) {
		t.Fatalf("primary = %v, want the presence acquisition failure", primary)
	}
	if len(released) != 1 || !errors.Is(released[0], errExclusiveRelease) {
		t.Fatalf("released = %v, want the exclusive release failure", released)
	}
	if exclusive.released != 1 {
		t.Errorf("exclusive released %d times, want 1", exclusive.released)
	}
	if presence.acquired != 1 || presence.released != 0 {
		t.Errorf("presence acquired %d, released %d; want one failed acquisition and no release", presence.acquired, presence.released)
	}
	if got := h.read("a.txt"); got != "one changed" {
		t.Errorf("an apply that never held its locks wrote %q", got)
	}
}
