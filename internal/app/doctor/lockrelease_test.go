package doctor

import (
	"context"
	"errors"
	"os"
	"testing"

	"awarer/internal/app/lockrelease"
	dom "awarer/internal/domain/doctor"
	"awarer/internal/domain/paths"
	"awarer/internal/infra/checkpointjson"
)

// failingRelease is a LockAcquirer whose release reports releaseErr after running
// before, if set. It counts both calls so a witness can tell a release that was
// attempted from one that was skipped.
type failingRelease struct {
	before             func()
	releaseErr         error
	acquired, released int
}

func (f *failingRelease) Acquire() (func() error, error) {
	f.acquired++
	if f.before != nil {
		f.before()
	}
	return func() error { f.released++; return f.releaseErr }, nil
}

var errDoctorRelease = errors.New("doctor collector release failed")

// TestRepairReleaseFailureIsReportedWithTheCompletedRepairs witnesses that a repair
// pass that removed an incomplete publication, then failed to release the collector
// lock, returns the report of that repair with an error that is only the release
// failure, and the remnant stays removed.
func TestRepairReleaseFailureIsReportedWithTheCompletedRepairs(t *testing.T) {
	e := newEnv(t)
	dir := e.emptyCheckpointDir(t)
	locks := &failingRelease{releaseErr: errDoctorRelease}
	d := noGit()
	d.Locks = locks

	res, err := New(d).Run(context.Background(), Request{Project: e.project, Resolved: resolvedConfig(e.cfg), Repair: true})
	released, primary := lockrelease.Split(err)
	if err == nil || primary != nil {
		t.Fatalf("err = %v (primary %v), want only the release failure", err, primary)
	}
	if len(released) != 1 || !errors.Is(released[0], errDoctorRelease) {
		t.Fatalf("released = %v, want exactly the collector release failure", released)
	}
	if locks.acquired != 1 || locks.released != 1 {
		t.Errorf("acquired %d, released %d; want one of each", locks.acquired, locks.released)
	}
	if res.Summary().Repaired == 0 {
		t.Fatalf("the completed repair was discarded with the release failure: %+v", res.Findings())
	}
	if got := findingsByCode(res, dom.CodeIncompletePublication); len(got) != 1 || !got[0].Repaired() {
		t.Fatalf("want the remnant reported repaired, got %+v", res.Findings())
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("remnant survived the repair: %v", err)
	}
}

// TestRepairReleaseFailureKeepsTheRepairsOwnFailureDistinct witnesses that a repair
// cancelled under the lock (as TestRemnantRepairCancellationIsAnInterruption provokes)
// whose release also fails returns the cancellation intact as the primary beside the
// release failure.
func TestRepairReleaseFailureKeepsTheRepairsOwnFailureDistinct(t *testing.T) {
	e := newEnv(t)
	e.emptyCheckpointDir(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	locks := &failingRelease{before: cancel, releaseErr: errDoctorRelease}
	d := noGit()
	d.Locks = locks

	_, err := New(d).Run(ctx, Request{Project: e.project, Resolved: resolvedConfig(e.cfg), Repair: true})
	released, primary := lockrelease.Split(err)
	if !errors.Is(primary, context.Canceled) {
		t.Fatalf("primary = %v, want context.Canceled", primary)
	}
	if len(released) != 1 || !errors.Is(released[0], errDoctorRelease) {
		t.Fatalf("released = %v, want the collector release failure", released)
	}
	if locks.released != 1 {
		t.Errorf("release called %d times, want 1", locks.released)
	}
}

// TestRepairStoppedPartWayKeepsTheRepairsItCompleted removes one incomplete
// publication, is cancelled before the next, and then fails to release its lock. The
// report returned with the error must still show the completed repair — the first
// remnant is gone and reported repaired, the second stays unrepaired on disk — beside
// the cancellation as the primary failure and the release failure.
func TestRepairStoppedPartWayKeepsTheRepairsItCompleted(t *testing.T) {
	e := newEnv(t)
	dirs := []string{e.emptyCheckpointDir(t), e.emptyCheckpointDir(t)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	locks := &failingRelease{releaseErr: errDoctorRelease}
	d := noGit()
	d.Locks = locks
	svc := New(d)
	calls := 0
	svc.removeRemnant = func(ctx context.Context, layout paths.Layout, action dom.RepairAction) (checkpointjson.Remnant, error) {
		calls++
		if calls == 2 {
			cancel() // an operator's Ctrl+C lands as the second removal starts
		}
		return removeRemnant(ctx, layout, action)
	}

	res, err := svc.Run(ctx, Request{Project: e.project, Resolved: resolvedConfig(e.cfg), Repair: true})
	released, primary := lockrelease.Split(err)
	if !errors.Is(primary, context.Canceled) {
		t.Fatalf("primary = %v, want context.Canceled", primary)
	}
	if len(released) != 1 || !errors.Is(released[0], errDoctorRelease) || locks.released != 1 {
		t.Fatalf("released = %v (release calls %d), want the one collector release failure", released, locks.released)
	}
	if calls != 2 {
		t.Fatalf("remnant removals = %d, want the completed one and the cancelled one", calls)
	}
	got := findingsByCode(res, dom.CodeIncompletePublication)
	repaired := 0
	for _, f := range got {
		if f.Repaired() {
			repaired++
		}
	}
	if len(got) != 2 || repaired != 1 || res.Summary().Repaired != 1 {
		t.Fatalf("report = %+v, want both remnants with exactly the completed one repaired", res.Findings())
	}
	gone := 0
	for _, dir := range dirs {
		if _, err := os.Lstat(dir); os.IsNotExist(err) {
			gone++
		}
	}
	if gone != 1 {
		t.Errorf("%d remnant(s) removed on disk, want exactly the reported one", gone)
	}
}

// TestRepairInterruptedAfterAConfirmedRemovalRecordsIt: the interruption lands just
// after the repository confirmed a remnant's removal. The removal is done, so the
// report must show it repaired beside the interruption and the release failure. When
// the repository instead reports the interruption itself, the outcome is unknown and
// nothing is marked repaired.
func TestRepairInterruptedAfterAConfirmedRemovalRecordsIt(t *testing.T) {
	for _, tc := range []struct {
		name         string
		reportCancel bool
		wantRepaired int
	}{
		{"removal confirmed", false, 1},
		{"removal reports the interruption", true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			dir := e.emptyCheckpointDir(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			locks := &failingRelease{releaseErr: errDoctorRelease}
			d := noGit()
			d.Locks = locks
			svc := New(d)
			svc.removeRemnant = func(ctx context.Context, layout paths.Layout, action dom.RepairAction) (checkpointjson.Remnant, error) {
				rem, err := removeRemnant(ctx, layout, action)
				cancel() // Ctrl+C arrives once the repository has returned
				if err == nil && tc.reportCancel {
					err = ctx.Err()
				}
				return rem, err
			}

			res, err := svc.Run(ctx, Request{Project: e.project, Resolved: resolvedConfig(e.cfg), Repair: true})
			released, primary := lockrelease.Split(err)
			if !errors.Is(primary, context.Canceled) {
				t.Fatalf("primary = %v, want context.Canceled", primary)
			}
			if len(released) != 1 || !errors.Is(released[0], errDoctorRelease) {
				t.Fatalf("released = %v, want the collector release failure", released)
			}
			if _, err := os.Lstat(dir); !os.IsNotExist(err) {
				t.Fatalf("remnant still on disk: %v", err)
			}
			got := findingsByCode(res, dom.CodeIncompletePublication)
			if len(got) != 1 || res.Summary().Repaired != tc.wantRepaired || got[0].Repaired() != (tc.wantRepaired == 1) {
				t.Fatalf("report = %+v (repaired %d), want %d repaired", res.Findings(), res.Summary().Repaired, tc.wantRepaired)
			}
		})
	}
}
