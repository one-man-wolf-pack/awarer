package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	apprun "awarer/internal/app/run"
)

// releaseFailingLock holds the real run presence lock and releases it, then reports
// a release failure, so the command sees a completed run whose lock "stayed". before,
// when set, runs after the real release and before the failure is reported.
type releaseFailingLock struct {
	inner  apprun.LockAcquirer
	before func()
}

var errDisplayRelease = errors.New("presence token could not be withdrawn")

func (l releaseFailingLock) Acquire() (func() error, error) {
	release, err := l.inner.Acquire()
	if err != nil {
		return nil, err
	}
	return func() error {
		if err := release(); err != nil {
			return err
		}
		if l.before != nil {
			l.before()
		}
		return errDisplayRelease
	}, nil
}

// failRunRelease makes every run presence release in this test fail after the real
// release, running before first. The seam is package state, so callers do not run in
// parallel.
func failRunRelease(t *testing.T, before func()) {
	t.Helper()
	prev := runLocks
	runLocks = func(l apprun.LockAcquirer) apprun.LockAcquirer { return releaseFailingLock{inner: l, before: before} }
	t.Cleanup(func() { runLocks = prev })
}

func runArgs(root, display string, extra ...string) []string {
	args := []string{"run", "--root", root, "--cwd", root}
	if display != "" {
		args = append(args, "--display", display)
	}
	return append(append(args, extra...), "--")
}

// assertReleaseFailure checks the failure every display mode shares: awa's exit 1,
// the awa diagnostic naming the child's outcome and the run, and no ordinary footer
// suggesting the wrapper succeeded.
func assertReleaseFailure(t *testing.T, code int, stderr string, outcome string) {
	t.Helper()
	if code != int(ExitGenericError) {
		t.Fatalf("exit = %d, want 1 for the release failure\nstderr: %s", code, stderr)
	}
	for _, want := range []string{outcome, "releasing a lock this command held failed", errDisplayRelease.Error(), "awa doctor"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr missing %q:\n%s", want, stderr)
		}
	}
	for _, footer := range []string{"awa run: ", "inspect: awa run show"} {
		if strings.Contains(stderr, footer) {
			t.Errorf("stderr carries the ordinary footer %q:\n%s", footer, stderr)
		}
	}
}

// TestReleaseFailedMissKeepsItsLiveDisplay runs a command whose presence release
// fails after it completed. The requested display must still show what the live rings
// hold — the store's runs are removed before the failure is reported, so a display
// that reread the stored log instead would show nothing — full output must appear
// exactly once, none must stay silent, and --json must leave stdout empty.
func TestReleaseFailedMissKeepsItsLiveDisplay(t *testing.T) {
	root := initProject(t)
	runsDir := filepath.Join(root, ".awa", "runs")
	if _, err := os.Stat(runsDir); err != nil {
		t.Fatalf("run store directory: %v", err)
	}
	failRunRelease(t, func() { _ = os.RemoveAll(runsDir) })
	const outcome = "the command ran and exited 3"
	lines := "line1\nline2\nline3\nline4\nline5\n"
	cmd := func(mode string) []string {
		// A distinct command per mode keeps every invocation a fresh execution.
		return child(t, "out", "line1", "out", "line2", "out", "line3", "out", "line4", "out", "line5", "err", "problem "+mode, "exit", "3")
	}

	t.Run("tail", func(t *testing.T) {
		code, stdout, stderr := run(append(runArgs(root, "tail:2"), cmd("tail")...)...)
		assertReleaseFailure(t, code, stderr, outcome)
		if stdout != "line4\nline5\n" {
			t.Errorf("tail stdout = %q, want the last two live lines", stdout)
		}
		for _, want := range []string{"last 2 line(s) of stdout", "last 1 line(s) of stderr", "problem tail"} {
			if !strings.Contains(stderr, want) {
				t.Errorf("stderr missing %q:\n%s", want, stderr)
			}
		}
	})
	t.Run("summary", func(t *testing.T) {
		code, stdout, stderr := run(append(runArgs(root, "summary"), cmd("summary")...)...)
		assertReleaseFailure(t, code, stderr, outcome)
		if stdout != "" {
			t.Errorf("summary stdout = %q, want the excerpt on stderr only", stdout)
		}
		for _, want := range []string{"summary view:", "line5", "problem summary"} {
			if !strings.Contains(stderr, want) {
				t.Errorf("stderr missing %q:\n%s", want, stderr)
			}
		}
	})
	t.Run("full", func(t *testing.T) {
		code, stdout, stderr := run(append(runArgs(root, "full"), cmd("full")...)...)
		assertReleaseFailure(t, code, stderr, outcome)
		if stdout != lines {
			t.Errorf("full stdout = %q, want the streamed output exactly once", stdout)
		}
		if n := strings.Count(stderr, "problem full"); n != 1 {
			t.Errorf("full stderr carries the child's stderr %d times, want once:\n%s", n, stderr)
		}
	})
	t.Run("none", func(t *testing.T) {
		code, stdout, stderr := run(append(runArgs(root, "none"), cmd("none")...)...)
		assertReleaseFailure(t, code, stderr, outcome)
		if stdout != "" || strings.Contains(stderr, "problem none") || strings.Contains(stderr, "line5") {
			t.Errorf("none displayed child output: stdout %q stderr:\n%s", stdout, stderr)
		}
	})
	t.Run("json", func(t *testing.T) {
		code, stdout, stderr := run(append(runArgs(root, "tail:2", "--json"), cmd("json")...)...)
		if code != int(ExitGenericError) {
			t.Fatalf("exit = %d, want 1\nstderr: %s", code, stderr)
		}
		if stdout != "" {
			t.Errorf("--json stdout = %q, want empty", stdout)
		}
		if strings.Contains(stderr, "line5") || strings.Contains(stderr, "problem json") {
			t.Errorf("--json displayed child output on stderr:\n%s", stderr)
		}
	})
}

// TestReleaseFailedHitKeepsItsReplayDisplay selects a recorded run from the cache and
// then fails the presence release. The hit's display goes through the ordinary replay
// renderer for every mode, and the diagnostic names the replayed run and its exit.
func TestReleaseFailedHitKeepsItsReplayDisplay(t *testing.T) {
	root := initProject(t)
	lines := "line1\nline2\nline3\nline4\nline5\n"
	if code, _, stderr := run(append(runArgs(root, ""), childLines(t)...)...); code != 0 {
		t.Fatalf("recording run exit = %d, stderr = %q", code, stderr)
	}
	failRunRelease(t, nil)
	const outcome = "was replayed from the cache with its recorded exit 0"

	for _, tc := range []struct {
		mode, stdout, stderrWant string
	}{
		{"tail:2", "line4\nline5\n", "last 2 line(s) of stdout"},
		{"summary", "", "summary view:"},
		{"full", lines, ""},
		{"none", "", ""},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			code, stdout, stderr := run(append(runArgs(root, tc.mode), childLines(t)...)...)
			assertReleaseFailure(t, code, stderr, outcome)
			if stdout != tc.stdout {
				t.Errorf("stdout = %q, want %q", stdout, tc.stdout)
			}
			if tc.stderrWant != "" && !strings.Contains(stderr, tc.stderrWant) {
				t.Errorf("stderr missing %q:\n%s", tc.stderrWant, stderr)
			}
			if tc.mode == "summary" && !strings.Contains(stderr, "line5") {
				t.Errorf("summary excerpt missing the replayed output:\n%s", stderr)
			}
		})
	}
}

// TestReleaseFailedHitDisplayFailureKeepsTheReleaseFailure removes the replayed run's
// stored output before the release fails, so the replay display itself fails. That
// failure is reported as a note; the command still exits with the release failure and
// names the replayed run.
func TestReleaseFailedHitDisplayFailureKeepsTheReleaseFailure(t *testing.T) {
	root := initProject(t)
	if code, _, stderr := run(append(runArgs(root, ""), childLines(t)...)...); code != 0 {
		t.Fatalf("recording run exit = %d, stderr = %q", code, stderr)
	}
	runsDir := filepath.Join(root, ".awa", "runs")
	failRunRelease(t, func() { _ = os.RemoveAll(runsDir) })
	code, stdout, stderr := run(append(runArgs(root, "tail:2"), childLines(t)...)...)
	assertReleaseFailure(t, code, stderr, "was replayed from the cache with its recorded exit 0")
	if stdout != "" {
		t.Errorf("stdout = %q, want nothing from the unavailable replay", stdout)
	}
	if !strings.Contains(stderr, "note: could not display the replayed output") {
		t.Errorf("stderr missing the display-failure note:\n%s", stderr)
	}
}
