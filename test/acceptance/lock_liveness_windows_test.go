//go:build windows

package acceptance

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// startLockHolder starts the built binary in dir without waiting for it.
func startLockHolder(t *testing.T, dir string, args ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(awaBinary(), args...)
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		t.Fatalf("starting awa %v: %v", args, err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return cmd
}

// waitFor polls cond until it holds or the deadline passes. It waits for a state
// another process publishes; it is not itself evidence of ordering.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// lockFiles returns name → contents for every token in the project's locks dir; the
// token staging directory holds no tokens and is not listed.
func lockFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	dir := filepath.Join(root, ".awa", "locks")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("reading locks: %v", err)
	}
	out := map[string]string{}
	for _, e := range entries {
		if e.Name() == "staging" && e.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatalf("reading lock %s: %v", e.Name(), err)
		}
		out[e.Name()] = string(raw)
	}
	return out
}

func setLockTimeout(t *testing.T, root, timeout string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, ".awa", "config.toml"),
		[]byte("[locks]\ntimeout = \""+timeout+"\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// terminate kills a real awa process the way a closed console or a CI cancellation
// does (TerminateProcess), and waits for that exact process to be gone.
func terminate(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("terminating awa: %v", err)
	}
	_ = cmd.Wait()
}

// TestKilledWriterAndCollectorRecoverOnWindows is the AUD-083 scenario with real awa
// processes. A running `awa run` holds a writer token and a running `awa doctor
// --repair`, waiting that writer out, holds the collector token. While they live they
// protect: gc retains, doctor reports nothing stale, and a checkpoint times out behind
// the collector. Once both are terminated, read-only doctor reports both tokens stale
// and changes nothing, `awa doctor --repair` reclaims them, and gc, checkpoint and run
// proceed under their ordinary contracts.
func TestKilledWriterAndCollectorRecoverOnWindows(t *testing.T) {
	root := initProject(t)
	h := helper(t)
	setLockTimeout(t, root, "1s")
	write(t, root, "a.txt", "aaa")
	if code, _, stderr := awa(t, root, "checkpoint"); code != 0 {
		t.Fatalf("seed checkpoint: %d %q", code, stderr)
	}

	// A live writer: awa run around a long-running child that records its pid, so the
	// orphaned child can be stopped once its awa parent is killed.
	pidfile := filepath.Join(t.TempDir(), "child.pid")
	writer := startLockHolder(t, root, "run", "--record", "--stdin", "null", "--", h, "-sleep", "600000", "-pidfile", pidfile)
	waitFor(t, "the writer's presence token", func() bool {
		for name := range lockFiles(t, root) {
			if strings.HasPrefix(name, "run-") {
				return true
			}
		}
		return false
	})
	waitFor(t, "the writer's child", func() bool { _, err := os.Stat(pidfile); return err == nil })
	t.Cleanup(func() {
		raw, err := os.ReadFile(pidfile)
		if err != nil {
			return
		}
		if pid, err := strconv.Atoi(string(raw)); err == nil {
			if p, err := os.FindProcess(pid); err == nil {
				_ = p.Kill()
				_, _ = p.Wait()
			}
		}
	})

	// Live writer control: nothing stale, gc retains.
	if code, out, stderr := awa(t, root, "doctor"); strings.Contains(out, "lock-stale") {
		t.Fatalf("doctor with a live writer reported a stale lock: %d %q %q", code, out, stderr)
	}
	if code, out, stderr := awa(t, root, "gc"); code != 0 || !strings.Contains(out, "lock prevents deletion") {
		t.Fatalf("gc with a live writer: %d %q %q", code, out, stderr)
	}

	// A live collector: doctor --repair takes gc.lock and waits the writer out.
	setLockTimeout(t, root, "600s")
	collector := startLockHolder(t, root, "doctor", "--repair")
	waitFor(t, "the collector token", func() bool {
		return strings.Contains(lockFiles(t, root)["gc.lock"], `"doctor-repair"`)
	})
	setLockTimeout(t, root, "1s")
	write(t, root, "b.txt", "bbb")
	if code, _, stderr := awa(t, root, "checkpoint"); code != 6 {
		t.Fatalf("checkpoint behind a live collector: exit %d %q, want 6", code, stderr)
	}

	terminate(t, collector)
	terminate(t, writer)

	before := lockFiles(t, root)
	if len(before) != 2 {
		t.Fatalf("locks left by the killed processes = %v, want the writer and collector tokens", before)
	}
	code, out, stderr := awa(t, root, "doctor")
	if code != 5 || strings.Count(out, "lock-stale") != 2 || strings.Contains(out, "lock-unknown") {
		t.Fatalf("read-only doctor after the owners died: %d %q %q", code, out, stderr)
	}
	if after := lockFiles(t, root); len(after) != len(before) || after["gc.lock"] != before["gc.lock"] {
		t.Fatalf("read-only doctor changed the locks: before %v after %v", before, after)
	}

	code, out, stderr = awa(t, root, "doctor", "--repair")
	if code != 0 || strings.Contains(out, "repair-failed") {
		t.Fatalf("doctor --repair after the owners died: %d %q %q", code, out, stderr)
	}
	if left := lockFiles(t, root); len(left) != 0 {
		t.Fatalf("locks after repair = %v, want none", left)
	}

	if code, out, stderr := awa(t, root, "gc"); code != 0 || strings.Contains(out, "lock prevents deletion") {
		t.Fatalf("gc after repair: %d %q %q", code, out, stderr)
	}
	if code, _, stderr := awa(t, root, "checkpoint"); code != 0 {
		t.Fatalf("checkpoint after repair: %d %q", code, stderr)
	}
	if code, stdout, stderr := awa(t, root, "run", "--stdin", "null", "--", h, "-out", "ok"); code != 0 || stdout != "ok" {
		t.Fatalf("run after repair: %d %q %q", code, stdout, stderr)
	}
}

// TestKilledCollectorDoesNotBlockWritersOnWindows: a collector token whose owner is
// gone stops blocking writers without any repair, and the next gc reclaims it by
// taking the lock.
func TestKilledCollectorDoesNotBlockWritersOnWindows(t *testing.T) {
	root := initProject(t)
	h := helper(t)
	setLockTimeout(t, root, "1s")
	pidfile := filepath.Join(t.TempDir(), "child.pid")
	writer := startLockHolder(t, root, "run", "--record", "--stdin", "null", "--", h, "-sleep", "600000", "-pidfile", pidfile)
	waitFor(t, "the writer's child", func() bool { _, err := os.Stat(pidfile); return err == nil })
	t.Cleanup(func() {
		raw, _ := os.ReadFile(pidfile)
		if pid, err := strconv.Atoi(string(raw)); err == nil {
			if p, err := os.FindProcess(pid); err == nil {
				_ = p.Kill()
				_, _ = p.Wait()
			}
		}
	})
	setLockTimeout(t, root, "600s")
	collector := startLockHolder(t, root, "doctor", "--repair")
	waitFor(t, "the collector token", func() bool {
		return strings.Contains(lockFiles(t, root)["gc.lock"], `"doctor-repair"`)
	})
	setLockTimeout(t, root, "1s")
	terminate(t, collector)
	terminate(t, writer)

	write(t, root, "c.txt", "ccc")
	if code, _, stderr := awa(t, root, "checkpoint"); code != 0 {
		t.Fatalf("checkpoint past a dead collector: %d %q", code, stderr)
	}
	if code, out, stderr := awa(t, root, "gc"); code != 0 {
		t.Fatalf("gc reclaiming a dead collector: %d %q %q", code, out, stderr)
	}
	if _, ok := lockFiles(t, root)["gc.lock"]; ok {
		t.Fatal("gc.lock still present after gc reclaimed and released it")
	}
}
