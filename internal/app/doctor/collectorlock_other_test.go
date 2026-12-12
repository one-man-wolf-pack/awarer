//go:build !darwin && !linux && !freebsd

package doctor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	dom "awarer/internal/domain/doctor"
	"awarer/internal/infra/gitmeta"
	"awarer/internal/infra/lockfile"
)

// TestUnrecognizedCollectorLockReported asserts the file-content fallback's doctor
// contract. Without flock, an unrecognized gc.lock is not self-healing — the acquire
// path refuses it rather than reacquiring, so it blocks every collector — and doctor
// surfaces it as a lock-unknown finding. Like any unknown lock it is never removed.
// (The flock backend treats it as a harmless leftover — see collectorlock_unix_test.go.)
func TestUnrecognizedCollectorLockReported(t *testing.T) {
	e := newEnv(t)
	layout, _ := e.project.Paths()
	lockPath := filepath.Join(layout.LocksDir(), lockfile.CollectorLockName)
	if err := os.WriteFile(lockPath, []byte("garbage not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := e.run(t, noGit(), Request{Repair: true})
	if got := findingsByCode(res, dom.CodeLockUnknown); len(got) != 1 || got[0].Repairable() {
		t.Fatalf("want one non-repairable lock-unknown for an unrecognized gc.lock, got %+v", res.Findings())
	}
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("unknown collector lock must not be removed: %v", err)
	}
}

// writeExclusiveToken writes a recognized exclusive token owned by pid on thishost.
func writeExclusiveToken(t *testing.T, path string, op lockfile.Operation, pid int) []byte {
	t.Helper()
	data, err := lockfile.Encode(lockfile.Record{Operation: string(op), PID: pid, Hostname: "thishost", CreatedAt: time.Unix(1_700_000_000, 0).UTC()})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return data
}

// deadOwnerDeps reports pid 424242 gone and every other owner alive.
func deadOwnerDeps() Deps {
	return Deps{
		Git:          fakeTracker{tr: gitmeta.Tracking{InRepo: false}},
		Hostname:     "thishost",
		ProcessAlive: func(pid int) bool { return pid != 424242 },
		Now:          func() time.Time { return time.Unix(1_700_000_100, 0).UTC() },
	}
}

// collectorAcquirer is doctor's repair acquisition over the real lockfile backend. At
// release it records whether the token on disk was still the one it published, so a
// repair pass that unlinked the reclaimed path would be caught.
type collectorAcquirer struct {
	root, locks string
	owner       lockfile.Owner
	keptOwn     *bool
}

func (c collectorAcquirer) Acquire() (func() error, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	lease, err := lockfile.AcquireCollectorExclusive(ctx, c.root, c.locks, lockfile.OpDoctorRepair, c.owner)
	if err != nil {
		return nil, err
	}
	return func() error {
		raw, err := os.ReadFile(filepath.Join(c.locks, lockfile.CollectorLockName))
		*c.keptOwn = err == nil && strings.Contains(string(raw), `"pid": 777`)
		return lease.Release()
	}, nil
}

// TestStaleCollectorTokenIsReclaimedByRepairAcquisition: on the file-token backend a
// collector token whose owner is proved gone no longer protects anything, so read-only
// doctor reports it as a repairable stale lock, naming the recovery, and changes
// nothing. doctor --repair settles it by taking the collector lock — the backend
// reclaims the stale token and publishes the repair's own under the same name — and
// must not then unlink that path, which would delete its own protection. The token is
// gone only once the repair releases.
func TestStaleCollectorTokenIsReclaimedByRepairAcquisition(t *testing.T) {
	e := newEnv(t)
	layout, _ := e.project.Paths()
	lockPath := filepath.Join(layout.LocksDir(), lockfile.CollectorLockName)
	stale := writeExclusiveToken(t, lockPath, lockfile.OpGC, 424242)

	res := e.run(t, deadOwnerDeps(), Request{})
	got := findingsByCode(res, dom.CodeLockStale)
	if len(got) != 1 || !got[0].Repairable() || !strings.Contains(got[0].Message(), "awa doctor --repair") {
		t.Fatalf("want one repairable lock-stale naming doctor --repair, got %+v", res.Findings())
	}
	if raw, err := os.ReadFile(lockPath); err != nil || string(raw) != string(stale) {
		t.Fatalf("read-only doctor changed the token: %q, %v", raw, err)
	}

	var keptOwn bool
	d := deadOwnerDeps()
	d.Locks = collectorAcquirer{root: layout.Root(), locks: layout.LocksDir(), keptOwn: &keptOwn,
		owner: lockfile.Owner{Hostname: "thishost", PID: 777, Alive: d.ProcessAlive}}
	res = e.run(t, d, Request{Repair: true})
	got = findingsByCode(res, dom.CodeLockStale)
	if len(got) != 1 || !got[0].Repaired() {
		t.Fatalf("want the stale collector token repaired, got %+v", res.Findings())
	}
	if failed := findingsByCode(res, dom.CodeRepairFailed); len(failed) != 0 {
		t.Fatalf("unexpected repair failure: %+v", failed)
	}
	if !keptOwn {
		t.Fatal("the repair pass removed or replaced the collector token it was holding")
	}
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatalf("collector token should be gone after the repair released it: %v", err)
	}
}

// TestStaleCollectorTokenIsNeverRemovedByPath: without the collector lock held, the
// repair pass has no authority over a stale gc.lock — another collector may have
// reclaimed the name since the diagnosis — so it reports a failed repair and leaves the
// file.
func TestStaleCollectorTokenIsNeverRemovedByPath(t *testing.T) {
	e := newEnv(t)
	layout, _ := e.project.Paths()
	lockPath := filepath.Join(layout.LocksDir(), lockfile.CollectorLockName)
	writeExclusiveToken(t, lockPath, lockfile.OpGC, 424242)

	res := e.run(t, deadOwnerDeps(), Request{Repair: true})
	if got := findingsByCode(res, dom.CodeLockStale); len(got) != 1 || got[0].Repaired() {
		t.Fatalf("want the stale token unrepaired, got %+v", res.Findings())
	}
	if failed := findingsByCode(res, dom.CodeRepairFailed); len(failed) != 1 {
		t.Fatalf("want one repair-failed finding, got %+v", res.Findings())
	}
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("a stale exclusive token must not be removed by path: %v", err)
	}
}

// TestStaleRestoreTokenNamesItsRecovery: a stale restore.lock is reclaimed by the next
// restore --apply, which doctor does not run, so it is a non-repairable warning naming
// that recovery and the file is left for it.
func TestStaleRestoreTokenNamesItsRecovery(t *testing.T) {
	e := newEnv(t)
	layout, _ := e.project.Paths()
	lockPath := filepath.Join(layout.LocksDir(), lockfile.RestoreLockName)
	writeExclusiveToken(t, lockPath, lockfile.OpRestore, 424242)

	res := e.run(t, deadOwnerDeps(), Request{Repair: true})
	got := findingsByCode(res, dom.CodeLockStale)
	if len(got) != 1 || got[0].Repairable() || !strings.Contains(got[0].Message(), "restore --apply") {
		t.Fatalf("want one non-repairable lock-stale naming restore --apply, got %+v", res.Findings())
	}
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("stale restore token must be left for restore: %v", err)
	}
}

// TestLiveExclusiveTokenIsHealthy: a held exclusive token is ordinary work, not a
// finding.
func TestLiveExclusiveTokenIsHealthy(t *testing.T) {
	for _, name := range []string{lockfile.CollectorLockName, lockfile.RestoreLockName} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			layout, _ := e.project.Paths()
			writeExclusiveToken(t, filepath.Join(layout.LocksDir(), name), lockfile.OpGC, 4242)
			res := e.run(t, deadOwnerDeps(), Request{})
			if got := append(findingsByCode(res, dom.CodeLockStale), findingsByCode(res, dom.CodeLockUnknown)...); len(got) != 0 {
				t.Fatalf("a live exclusive token must not be a finding, got %+v", got)
			}
		})
	}
}
