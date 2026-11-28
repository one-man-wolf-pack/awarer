package gc

import (
	"context"
	"errors"
	"testing"
	"time"

	"awarer/internal/app/lockrelease"
	"awarer/internal/infra/blake3hash"
	"awarer/internal/infra/lockfile"
	"awarer/internal/infra/runstore"
)

var errLeaseRelease = errors.New("collector lease release failed")

// TestCollectReleaseFailureIsReportedWithTheDeletions witnesses that a destructive
// collection that deleted an expired run, then failed to release its collector lease,
// returns the deletions with an error that is only the release failure, and the run
// stays deleted. The seam releases the real lease first, so the project is left
// unlocked exactly as after a release whose report alone failed.
func TestCollectReleaseFailureIsReportedWithTheDeletions(t *testing.T) {
	e := newEnv(t)
	now := time.Unix(1_700_100_000, 0).UTC()
	oldID := e.seedRun(t, "old", now.Add(-30*24*time.Hour))

	svc := New(Deps{
		Now:          func() time.Time { return now },
		Hostname:     "testhost",
		ProcessAlive: func(int) bool { return false },
	})
	releases := 0
	svc.releaseLease = func(l *lockfile.Lease) error {
		releases++
		if err := l.Release(); err != nil {
			t.Errorf("real lease release: %v", err)
		}
		return errLeaseRelease
	}

	res, err := svc.Collect(context.Background(), defaultReq(t), Request{Project: e.project, Config: e.cfg})
	released, primary := lockrelease.Split(err)
	if err == nil || primary != nil {
		t.Fatalf("err = %v (primary %v), want only the release failure", err, primary)
	}
	if len(released) != 1 || !errors.Is(released[0], errLeaseRelease) {
		t.Fatalf("released = %v, want exactly the lease release failure", released)
	}
	if releases != 1 {
		t.Errorf("lease released %d times, want 1", releases)
	}
	if es := res.ExecSummary(); es.Deleted == 0 || es.Failed != 0 {
		t.Fatalf("the deletions were discarded with the release failure: %+v", es)
	}
	layout, _ := e.project.Paths()
	if _, err := runstore.New(layout, blake3hash.New()).Get(oldID); err == nil {
		t.Fatal("the expired run reported deleted is still stored")
	}
}
