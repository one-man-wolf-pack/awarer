package cli

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"awarer/internal/app/lockrelease"
	"awarer/internal/infra/lockfile"
)

// observedAcquisition wraps the real presence and exclusive acquisitions. When the
// targeted one is entered it cancels the root context first — the operator's Ctrl+C
// arriving while that wait is under way — and it records what the real acquisition
// returned, so a witness asserts the typed cause, not only the exit.
type observedAcquisition struct {
	mu   sync.Mutex
	errs []error
}

func (o *observedAcquisition) record(err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.errs = append(o.errs, err)
}

func (o *observedAcquisition) last(t *testing.T) error {
	t.Helper()
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.errs) == 0 {
		t.Fatal("the targeted lock acquisition was never reached")
	}
	return o.errs[len(o.errs)-1]
}

// observeAcquisition installs the wrappers for one test. presence targets the writer
// presence wait, otherwise the exclusive lock named exclusive; cancel, when non-nil, is
// called on entering the targeted acquisition.
func observeAcquisition(t *testing.T, presence bool, exclusive string, cancel context.CancelFunc) *observedAcquisition {
	t.Helper()
	o := &observedAcquisition{}
	prevPresence, prevExclusive := acquirePresence, acquireExclusive
	acquirePresence = func(ctx context.Context, root, locksDir string, op lockfile.Operation, owner lockfile.Owner) (*lockfile.Lease, error) {
		if !presence {
			return prevPresence(ctx, root, locksDir, op, owner)
		}
		if cancel != nil {
			cancel()
		}
		lease, err := prevPresence(ctx, root, locksDir, op, owner)
		o.record(err)
		return lease, err
	}
	acquireExclusive = func(ctx context.Context, root, locksDir, name string, op lockfile.Operation, owner lockfile.Owner) (*lockfile.Lease, error) {
		if presence || name != exclusive {
			return prevExclusive(ctx, root, locksDir, name, op, owner)
		}
		if cancel != nil {
			cancel()
		}
		lease, err := prevExclusive(ctx, root, locksDir, name, op, owner)
		o.record(err)
		return lease, err
	}
	t.Cleanup(func() { acquirePresence, acquireExclusive = prevPresence, prevExclusive })
	return o
}

// holdLock takes the exclusive lock name for the test, as another live awa process
// would, until cleanup.
func holdLock(t *testing.T, root, name string) {
	t.Helper()
	lease, err := lockfile.AcquireExclusive(context.Background(), root, filepath.Join(root, ".awa", "locks"), name, lockfile.OpGC, lockfile.Owner{})
	if err != nil {
		t.Fatalf("holding %s: %v", name, err)
	}
	t.Cleanup(func() { _ = lease.Release() })
}

// lockWaitCase is one command whose lock wait the witness drives: setup prepares the
// project and returns the argv, held is the lock another process holds, and presence
// says whether the command meets it in its presence wait or in its own exclusive one.
// appOwned marks gc, whose wait belongs to its application service rather than these
// adapters: it is interrupted by a root context cancelled before it starts, which its
// first acquisition attempt meets under the held lease, and its typed cause is
// witnessed in the gc package.
type lockWaitCase struct {
	name     string
	held     string
	presence bool
	appOwned bool
	setup    func(t *testing.T, root string) []string
}

func lockWaitCases() []lockWaitCase {
	checkpointed := func(t *testing.T, root string) {
		t.Helper()
		writeFile(t, root, "a.txt", "one\n")
		if code, _, stderr := run("checkpoint", "--root", root, "-m", "baseline"); code != int(ExitSuccess) {
			t.Fatalf("baseline checkpoint exit = %d, stderr = %q", code, stderr)
		}
		writeFile(t, root, "a.txt", "two\n")
	}
	return []lockWaitCase{
		{"checkpoint", lockfile.CollectorLockName, true, false, func(t *testing.T, root string) []string {
			writeFile(t, root, "a.txt", "one\n")
			return []string{"checkpoint", "--root", root, "-m", "waits"}
		}},
		{"run", lockfile.CollectorLockName, true, false, func(t *testing.T, root string) []string {
			return []string{"run", "--root", root, "--cwd", root, "--stdin", "null", "--", childHelper(t), "out", "ran"}
		}},
		{"run rm", lockfile.CollectorLockName, true, false, func(t *testing.T, root string) []string {
			if code, _, stderr := run("run", "--root", root, "--cwd", root, "--stdin", "null", "--", childHelper(t), "out", "stored"); code != int(ExitSuccess) {
				t.Fatalf("seed run exit = %d, stderr = %q", code, stderr)
			}
			return []string{"run", "rm", "--root", root, "--command", "stored"}
		}},
		{"restore behind a collector", lockfile.CollectorLockName, true, false, func(t *testing.T, root string) []string {
			checkpointed(t, root)
			return []string{"restore", "--root", root, "--apply", "latest", "--all"}
		}},
		{"restore behind another restore", lockfile.RestoreLockName, false, false, func(t *testing.T, root string) []string {
			checkpointed(t, root)
			return []string{"restore", "--root", root, "--apply", "latest", "--all"}
		}},
		{"gc", lockfile.CollectorLockName, false, true, func(t *testing.T, root string) []string {
			return []string{"gc", "--root", root}
		}},
	}
}

// TestLockWaitInterruptionIsNotATimeout drives every command's lock wait under
// protection another holder really holds. Cancelling the root context during the wait
// exits 130 with the cancellation as its cause — the configured wait is an hour, so
// nothing but the interrupt can end it — and the zero timeout on the same held lock
// stays the lock-timeout exit 6.
func TestLockWaitInterruptionIsNotATimeout(t *testing.T) {
	for _, tc := range lockWaitCases() {
		t.Run(tc.name+"/interrupted", func(t *testing.T) {
			root := initProject(t)
			writeFile(t, root, ".awa/config.toml", "[locks]\ntimeout = \"1h\"\n")
			args := tc.setup(t, root)
			holdLock(t, root, tc.held)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			observed := observeAcquisition(t, tc.presence, tc.held, cancel)
			if tc.appOwned {
				cancel()
			}
			code, _, stderr := runCtx(ctx, args...)
			if code != int(ExitInterrupted) {
				t.Fatalf("exit = %d, want ExitInterrupted (%d); stderr = %q", code, ExitInterrupted, stderr)
			}
			if !tc.appOwned {
				if err := observed.last(t); !errors.Is(err, context.Canceled) || errors.Is(err, lockfile.ErrLockTimeout) {
					t.Fatalf("acquisition err = %v, want context.Canceled and no ErrLockTimeout", err)
				}
			}
		})
		t.Run(tc.name+"/zero timeout", func(t *testing.T) {
			root := initProject(t)
			writeFile(t, root, ".awa/config.toml", "[locks]\ntimeout = \"0s\"\n")
			args := tc.setup(t, root)
			holdLock(t, root, tc.held)

			observed := observeAcquisition(t, tc.presence, tc.held, nil)
			code, _, stderr := run(args...)
			if code != int(ExitLockTimeout) {
				t.Fatalf("exit = %d, want ExitLockTimeout (%d); stderr = %q", code, ExitLockTimeout, stderr)
			}
			if !tc.appOwned {
				if err := observed.last(t); !errors.Is(err, lockfile.ErrLockTimeout) || errors.Is(err, context.Canceled) {
					t.Fatalf("acquisition err = %v, want ErrLockTimeout", err)
				}
			}
		})
	}
}

// TestZeroTimeoutStillTakesAFreeLock: a zero wait fails fast only on held protection;
// with nothing holding the lock, a live checkpoint takes it and publishes.
func TestZeroTimeoutStillTakesAFreeLock(t *testing.T) {
	root := initProject(t)
	writeFile(t, root, ".awa/config.toml", "[locks]\ntimeout = \"0s\"\n")
	writeFile(t, root, "a.txt", "one\n")
	if code, _, stderr := run("checkpoint", "--root", root, "-m", "free"); code != int(ExitSuccess) {
		t.Fatalf("zero-timeout checkpoint on a free lock exit = %d, stderr = %q", code, stderr)
	}
}

// TestInterruptedOrTimedOutWaitKeepsItsExitBesideAReleaseFailure takes the error a real
// interrupted or expired presence wait returns and joins it to a failed release of a
// lock the command already held — restore's exclusive lock, released after its
// presence acquisition failed. The wait keeps its exit; the release failure is still
// reported, not discarded.
func TestInterruptedOrTimedOutWaitKeepsItsExitBesideAReleaseFailure(t *testing.T) {
	root := initProject(t)
	holdLock(t, root, lockfile.CollectorLockName)
	locks := filepath.Join(root, ".awa", "locks")
	waitErr := func(ctx context.Context) error {
		t.Helper()
		lease, err := lockfile.AcquirePresence(ctx, root, locks, lockfile.OpRestore, lockfile.Owner{})
		if err == nil {
			_ = lease.Release()
			t.Fatal("presence acquired behind a held collector lock")
		}
		return err
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, stop := context.WithTimeout(context.Background(), 0)
	defer stop()

	releaseErr := errors.New(`lockfile: releasing lock "restore.lock": input/output error`)
	for _, tc := range []struct {
		name string
		err  error
		want ExitCode
	}{
		{"interrupted", waitErr(cancelled), ExitInterrupted},
		{"timed out", waitErr(expired), ExitLockTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			joined := lockrelease.Join(tc.err, releaseErr)
			for name, classify := range map[string]func(error) error{
				"restore": classifyRestoreError, "checkpoint": classifyCheckpointError, "run": classifyRunError,
			} {
				err := classifyWithRelease(joined, "", classify)
				var coded *codedError
				if !errors.As(err, &coded) || coded.Code() != tc.want {
					t.Fatalf("%s: %v, want exit %d", name, err, tc.want)
				}
				for _, want := range []string{releaseErr.Error(), "awa doctor reports a lock left behind"} {
					if !strings.Contains(coded.Error(), want) {
						t.Errorf("%s: message %q missing %q", name, coded.Error(), want)
					}
				}
			}
		})
	}
}
