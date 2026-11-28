package run_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"awarer/internal/app/effectobserve"
	"awarer/internal/app/initcmd"
	"awarer/internal/app/lockrelease"
	apprun "awarer/internal/app/run"
	"awarer/internal/app/scanner"
	"awarer/internal/domain/config"
	"awarer/internal/domain/runcache"
	"awarer/internal/infra/blake3hash"
	"awarer/internal/infra/effectfs"
	"awarer/internal/infra/probegrants"
	"awarer/internal/infra/projfs"
	"awarer/internal/infra/runstore"
	"awarer/internal/infra/sqliteindex"
	"awarer/internal/infra/worktreefs"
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

var errRunRelease = errors.New("run presence release failed")

// failDeleteStore is the production store whose Delete fails for one run id, so rm
// stops part-way through its targets with a failure of its own.
type failDeleteStore struct {
	runcache.Store
	fail runcache.RunID
}

var errDelete = errors.New("delete refused")

func (s *failDeleteStore) Delete(id runcache.RunID) error {
	if id == s.fail {
		return errDelete
	}
	return s.Store.Delete(id)
}

// newLockedHarness is newHarness's production wiring with the run and rm presence
// acquirers set, which newHarness leaves nil. decorate, when non-nil, wraps the store
// the service sees; h.store stays the undecorated repository for assertions.
func newLockedHarness(t *testing.T, locks, rmLocks apprun.LockAcquirer, decorate func(runcache.Store) runcache.Store) *harness {
	t.Helper()
	root := t.TempDir()
	if _, err := initcmd.Run(initcmd.Request{Root: root, Profile: initcmd.ProfileDefault}); err != nil {
		t.Fatalf("init: %v", err)
	}
	proj, err := projfs.Open(root)
	if err != nil {
		t.Fatalf("open project: %v", err)
	}
	layout, err := proj.Paths()
	if err != nil {
		t.Fatalf("paths: %v", err)
	}
	hasher := blake3hash.New()
	idx, err := sqliteindex.Open(layout.IndexesDir())
	if err != nil {
		t.Fatalf("index: %v", err)
	}
	t.Cleanup(func() { _ = idx.Close() })
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	runner := &fakeRunner{stdout: "default-out\n", exit: runcache.ExitStatus{Kind: runcache.ExitNormal, Code: 0}, clock: clock}
	resolver := &fakeResolver{}
	prober := &fakeProber{stdout: map[string]string{}, status: map[string]runcache.FactStatus{}}
	env := &mapEnv{vars: map[string]string{}}
	store := runstore.New(layout, hasher)
	var svcStore runcache.Store = store
	if decorate != nil {
		svcStore = decorate(store)
	}
	grants := probegrants.NewAt(t.TempDir(), hasher)
	svc := apprun.New(apprun.Deps{
		Scanner:        scanner.New(worktreefs.New(), hasher, idx),
		Store:          svcStore,
		Runner:         runner,
		Prober:         prober,
		Grants:         grants,
		Resolver:       resolver,
		EffectObserver: effectobserve.New(effectfs.New(hasher), hasher),
		Env:            env,
		Clock:          clock,
		Hasher:         hasher,
		AwaVersion:     "test",
		Locks:          locks,
		RmLocks:        rmLocks,
	})
	return &harness{
		svc: svc, runner: runner, prober: prober, resolver: resolver, env: env, clock: clock, store: store,
		grants: grants, proj: proj, cfg: config.Defaults(), rootAbs: layout.Root(),
		cleanup: func() {},
	}
}

// requireOnlyRelease asserts err is exactly one release failure wrapping want, with
// no failure of the operation's own.
func requireOnlyRelease(t *testing.T, err, want error) {
	t.Helper()
	released, primary := lockrelease.Split(err)
	if err == nil || primary != nil {
		t.Fatalf("err = %v (primary %v), want only the release failure", err, primary)
	}
	if len(released) != 1 || !errors.Is(released[0], want) {
		t.Fatalf("released = %v, want exactly %v", released, want)
	}
}

// TestRunReleaseFailureKeepsTheRecordedRun witnesses that a run that executed and
// published its entry, then failed to release its presence lock, returns the run id
// and the child's exit code with an error that is only the release failure, and the
// stored run stays retrievable.
func TestRunReleaseFailureKeepsTheRecordedRun(t *testing.T) {
	locks := &failingRelease{releaseErr: errRunRelease}
	h := newLockedHarness(t, locks, nil, nil)

	res, err := h.svc.Run(context.Background(), h.request("echo", "x"))
	requireOnlyRelease(t, err, errRunRelease)
	if locks.acquired != 1 || locks.released != 1 {
		t.Errorf("acquired %d, released %d; want one of each", locks.acquired, locks.released)
	}
	if h.runner.calls != 1 || res.ExitCode != 0 || !res.Written {
		t.Fatalf("runner calls %d, exit %d, written %v; want one executed, stored run exiting 0", h.runner.calls, res.ExitCode, res.Written)
	}
	if res.RunID.IsZero() {
		t.Fatal("the recorded run's id was discarded with the release failure")
	}
	if _, err := h.store.Get(res.RunID); err != nil {
		t.Fatalf("recorded run unretrievable after the release failure: %v", err)
	}
}

// TestRunReleaseFailureKeepsTheChildsNonZeroExit witnesses that a child's own
// non-zero exit is the run's result, not its error: with a failing release the result
// still carries exit 3 and the error carries only the release failure.
func TestRunReleaseFailureKeepsTheChildsNonZeroExit(t *testing.T) {
	locks := &failingRelease{releaseErr: errRunRelease}
	h := newLockedHarness(t, locks, nil, nil)
	h.runner.exit = runcache.ExitStatus{Kind: runcache.ExitNormal, Code: 3}

	res, err := h.svc.Run(context.Background(), h.request("false"))
	requireOnlyRelease(t, err, errRunRelease)
	if res.ExitCode != 3 {
		t.Errorf("ExitCode = %d, want the child's 3", res.ExitCode)
	}
	if res.RunID.IsZero() {
		t.Fatal("the recorded failing run's id was discarded")
	}
	if _, err := h.store.Get(res.RunID); err != nil {
		t.Fatalf("recorded run unretrievable: %v", err)
	}
}

// TestRunReleaseFailureKeepsTheStartFailureDistinct witnesses that a run that failed
// on its own (the command could not start) and also failed to release returns both:
// Split yields the start failure intact as the primary beside the release failure.
func TestRunReleaseFailureKeepsTheStartFailureDistinct(t *testing.T) {
	locks := &failingRelease{releaseErr: errRunRelease}
	h := newLockedHarness(t, locks, nil, nil)
	h.runner.startErr = true

	_, err := h.svc.Run(context.Background(), h.request("nope"))
	released, primary := lockrelease.Split(err)
	if !errors.Is(primary, runcache.ErrStartFailed) {
		t.Fatalf("primary = %v, want the start failure", primary)
	}
	if errors.Is(primary, errRunRelease) {
		t.Errorf("primary %v also carries the release failure", primary)
	}
	if len(released) != 1 || !errors.Is(released[0], errRunRelease) {
		t.Fatalf("released = %v, want the presence release failure", released)
	}
	if locks.released != 1 {
		t.Errorf("release called %d times, want 1", locks.released)
	}
}

// TestRmReleaseFailureKeepsTheRemovedRuns witnesses that rm, having deleted its
// targets, reports them with an error that is only the release failure, and the runs
// are gone from the store.
func TestRmReleaseFailureKeepsTheRemovedRuns(t *testing.T) {
	rmLocks := &failingRelease{releaseErr: errRunRelease}
	h := newLockedHarness(t, nil, rmLocks, nil)
	var ids []string
	for i := range 2 {
		res, err := h.svc.Run(context.Background(), h.request("echo", fmt.Sprint(i)))
		if err != nil {
			t.Fatalf("seed run %d: %v", i, err)
		}
		ids = append(ids, res.RunID.String())
	}

	rm, err := h.svc.Rm(context.Background(), apprun.RmRequest{IDs: ids})
	requireOnlyRelease(t, err, errRunRelease)
	if rmLocks.acquired != 1 || rmLocks.released != 1 {
		t.Errorf("acquired %d, released %d; want one of each", rmLocks.acquired, rmLocks.released)
	}
	if len(rm.Removed) != 2 {
		t.Fatalf("Removed = %d runs, want both reported with the release failure", len(rm.Removed))
	}
	for _, e := range rm.Removed {
		if _, err := h.store.Get(e.ID); err == nil {
			t.Errorf("run %s reported removed but still stored", e.ID.Short())
		}
	}
}

// TestRmReleaseFailureKeepsThePartialRemovalAndItsOwnFailure witnesses that an rm
// stopped by its own deletion failure, and whose release also fails, returns the run
// it already removed together with both failures, the deletion failure as the primary.
func TestRmReleaseFailureKeepsThePartialRemovalAndItsOwnFailure(t *testing.T) {
	rmLocks := &failingRelease{releaseErr: errRunRelease}
	var failing *failDeleteStore
	h := newLockedHarness(t, nil, rmLocks, func(s runcache.Store) runcache.Store {
		failing = &failDeleteStore{Store: s}
		return failing
	})
	first, err := h.svc.Run(context.Background(), h.request("echo", "first"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := h.svc.Run(context.Background(), h.request("echo", "second"))
	if err != nil {
		t.Fatal(err)
	}
	failing.fail = second.RunID

	rm, err := h.svc.Rm(context.Background(), apprun.RmRequest{IDs: []string{first.RunID.String(), second.RunID.String()}})
	released, primary := lockrelease.Split(err)
	if !errors.Is(primary, errDelete) {
		t.Fatalf("primary = %v, want the deletion failure", primary)
	}
	if len(released) != 1 || !errors.Is(released[0], errRunRelease) {
		t.Fatalf("released = %v, want the presence release failure", released)
	}
	if len(rm.Removed) != 1 || rm.Removed[0].ID != first.RunID {
		t.Fatalf("Removed = %+v, want only the first run", rm.Removed)
	}
	if _, err := h.store.Get(first.RunID); err == nil {
		t.Error("the removed run is still stored")
	}
	if _, err := h.store.Get(second.RunID); err != nil {
		t.Errorf("the run whose deletion failed is gone: %v", err)
	}
}
