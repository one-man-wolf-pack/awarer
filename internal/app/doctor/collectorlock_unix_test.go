//go:build darwin || linux || freebsd

package doctor

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	dom "awarer/internal/domain/doctor"
	"awarer/internal/infra/gitmeta"
	"awarer/internal/infra/lockfile"
)

// TestUnrecognizedCollectorLockNotReported asserts the flock backend's doctor
// contract. Under flock the collector lock's contents are advisory: a live holder is
// detected by flock, and an unparsable file with no holder is a harmless leftover the
// next collector simply reacquires. Doctor must not turn it into a finding, and must
// never remove it. (The file-content fallback makes the opposite call — see
// collectorlock_other_test.go.)
func TestUnrecognizedCollectorLockNotReported(t *testing.T) {
	e := newEnv(t)
	layout, _ := e.project.Paths()
	lockPath := filepath.Join(layout.LocksDir(), lockfile.CollectorLockName)
	if err := os.WriteFile(lockPath, []byte("garbage not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := e.run(t, noGit(), Request{Repair: true})
	if got := findingsByCode(res, dom.CodeLockUnknown); len(got) != 0 {
		t.Fatalf("an unheld leftover gc.lock must not be a finding, got %+v", got)
	}
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("collector lock must not be removed: %v", err)
	}
}

// TestStaleExclusiveLocksNotRepaired covers every exclusive lock, not just the
// collector's, under the flock backend. An exclusive lock file is owned by the acquire
// path: it is deliberately left on disk after release, because unlinking it would
// break flock for a waiter, so a dead owner in its advisory record is not stale state.
// Doctor reading that as a repairable stale lock would make an ordinary "awa restore
// --apply" leave the project reporting a finding, and the repair pass could delete the
// very lock a live holder is standing on.
//
// The names come from lockfile so the classification stays semantic; a new
// exclusive lock added there without doctor's exemption is what this must catch. (The
// file-token fallback reports a stale token instead — see collectorlock_other_test.go.)
func TestStaleExclusiveLocksNotRepaired(t *testing.T) {
	for _, tc := range []struct {
		name string
		op   lockfile.Operation
	}{
		{name: lockfile.CollectorLockName, op: lockfile.OpGC},
		{name: lockfile.RestoreLockName, op: lockfile.OpRestore},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !lockfile.IsExclusiveLockName(tc.name) {
				t.Fatalf("%q is not classified as an exclusive lock name", tc.name)
			}
			e := newEnv(t)
			layout, _ := e.project.Paths()
			rec := lockfile.Record{Operation: string(tc.op), PID: 424242, Hostname: "thishost", CreatedAt: time.Unix(1_700_000_000, 0).UTC()}
			data, err := lockfile.Encode(rec)
			if err != nil {
				t.Fatal(err)
			}
			lockPath := filepath.Join(layout.LocksDir(), tc.name)
			if err := os.WriteFile(lockPath, data, 0o644); err != nil {
				t.Fatal(err)
			}

			d := Deps{
				Git:          fakeTracker{tr: gitmeta.Tracking{InRepo: false}},
				Hostname:     "thishost",
				ProcessAlive: func(int) bool { return false }, // owner provably gone (stale)
				Now:          func() time.Time { return time.Unix(1_700_000_100, 0).UTC() },
			}
			res := e.run(t, d, Request{Repair: true})
			if got := findingsByCode(res, dom.CodeLockStale); len(got) != 0 {
				t.Fatalf("an exclusive lock must not be a stale-lock finding, got %+v", got)
			}
			if _, err := os.Stat(lockPath); err != nil {
				t.Fatalf("doctor must not remove an exclusive lock: %v", err)
			}
		})
	}
}
