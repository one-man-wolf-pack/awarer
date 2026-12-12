package cli

import (
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"awarer/internal/app/lockrelease"
	"awarer/internal/infra/sqliteindex"
)

var errIndexClose = errors.New("injected index close failure")

// failIndexClose makes every writer-index close in this test fail after the real
// close, so no handle is left open. The seam is package state; callers are serial.
func failIndexClose(t *testing.T) {
	t.Helper()
	prev := closeIndex
	closeIndex = func(idx *sqliteindex.Index) error {
		_ = idx.Close()
		return errIndexClose
	}
	t.Cleanup(func() { closeIndex = prev })
}

// TestIndexedLockFinalCloseFailureStillReleases: a failed final close is recorded for
// the command, presence is still released, and a release failure at the same time
// stays a separate lock-release entry beside it.
func TestIndexedLockFinalCloseFailureStillReleases(t *testing.T) {
	for _, releaseFails := range []bool{false, true} {
		t.Run(map[bool]string{false: "release ok", true: "release fails too"}[releaseFails], func(t *testing.T) {
			f := newIndexLockFixture(t, 5*time.Second)
			if releaseFails {
				n := 0
				f.presence.releases = &n
				f.presence.releaseErr = func(int) error { return errors.New("token busy") }
			}
			failIndexClose(t)

			release, err := f.locker().Acquire()
			if err != nil {
				t.Fatal(err)
			}
			got := withIndexClose(lockrelease.Join(nil, release()), f.index.closeFailure())
			assertJournal(t, f.journal.snapshot(), "presence acquired", "presence released")

			released, primary := lockrelease.Split(got)
			if !errors.Is(primary, errIndexClose) {
				t.Fatalf("primary = %v, want the index close failure as the command's own failure", primary)
			}
			if want := map[bool]int{false: 0, true: 1}[releaseFails]; len(released) != want {
				t.Fatalf("release failures = %v, want %d", released, want)
			}
		})
	}
}

// TestCheckpointReportsIndexCloseFailureWithItsPublication: the checkpoint is
// published, then the index close fails. The command fails with that cause and names
// the published checkpoint; it is not reported as a lock left behind.
func TestCheckpointReportsIndexCloseFailureWithItsPublication(t *testing.T) {
	root := initProject(t)
	failIndexClose(t)

	code, _, stderr := run("checkpoint", "--root", root)
	if code != int(ExitGenericError) {
		t.Fatalf("exit = %d, want 1\nstderr: %s", code, stderr)
	}
	if !regexp.MustCompile(`checkpoint \S+ was published`).MatchString(stderr) {
		t.Errorf("stderr does not name the published checkpoint:\n%s", stderr)
	}
	for _, want := range []string{"closing worktree index", errIndexClose.Error()} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr missing %q:\n%s", want, stderr)
		}
	}
	if strings.Contains(stderr, "releasing a lock") || strings.Contains(stderr, "awa doctor") {
		t.Errorf("an index close failure was reported as a lock release:\n%s", stderr)
	}
}

// TestRunReportsIndexCloseAndReleaseFailures: a run completes, its index close fails
// and its presence release fails too. Both causes are reported beside the child's
// outcome.
func TestRunReportsIndexCloseAndReleaseFailures(t *testing.T) {
	root := initProject(t)
	failIndexClose(t)
	failRunRelease(t, nil)

	code, _, stderr := run(append(runArgs(root, "none"), child(t, "out", "x", "exit", "0")...)...)
	if code != int(ExitGenericError) {
		t.Fatalf("exit = %d, want 1\nstderr: %s", code, stderr)
	}
	for _, want := range []string{"the command ran and exited 0", "closing worktree index", errIndexClose.Error(), "releasing a lock this command held failed", errDisplayRelease.Error()} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr missing %q:\n%s", want, stderr)
		}
	}
}
