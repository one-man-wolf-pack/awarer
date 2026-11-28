//go:build !windows

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRunWhoseLockCannotBeReleasedReportsTheRecordedRun is the native end-to-end
// witness of a release failure: the wrapped command makes the project's lock
// directory read-only while awa holds its presence lock there, so withdrawing that
// lock genuinely fails. awa must exit 1 — not the child's 3 — leave stdout empty
// under --json, keep the requested human display, name the recorded run and the child's exit on stderr, and keep that
// run, with the child's own exit, in the store.
//
// A read-only directory refuses unlink only where POSIX permissions apply and the
// test is not root; that is the physical precondition of this witness.
func TestRunWhoseLockCannotBeReleasedReportsTheRecordedRun(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory write permission, so the release would not fail")
	}
	for _, mode := range []string{"human", "tail", "json"} {
		t.Run(mode, func(t *testing.T) {
			root := initProject(t)
			locks := filepath.Join(root, ".awa", "locks")
			t.Cleanup(func() { _ = os.Chmod(locks, 0o755) })
			args := []string{"run", "--root", root, "--cwd", root}
			switch mode {
			case "json":
				args = append(args, "--json")
			case "tail":
				args = append(args, "--display", "tail:5")
			}
			args = append(append(args, "--"), child(t, "out", "visible-line", "chmod", locks, "555", "exit", "3")...)
			code, stdout, stderr := run(args...)
			if code != int(ExitGenericError) {
				t.Fatalf("exit = %d, want 1 for the release failure\nstderr: %s", code, stderr)
			}
			switch {
			case mode == "json" && stdout != "":
				t.Errorf("--json stdout = %q, want empty: no document claims success", stdout)
			case mode != "json" && stdout != "visible-line\n":
				// Full streamed it live and tail shows it from its ring: once either way.
				t.Errorf("%s stdout = %q, want the child's line exactly once", mode, stdout)
			}
			if mode == "tail" && !strings.Contains(stderr, "last 1 line(s) of stdout") {
				t.Errorf("tail display missing on release failure:\n%s", stderr)
			}
			for _, want := range []string{"the command ran and exited 3", "was recorded", "releasing a lock this command held failed", "awa doctor"} {
				if !strings.Contains(stderr, want) {
					t.Errorf("stderr missing %q:\n%s", want, stderr)
				}
			}

			if err := os.Chmod(locks, 0o755); err != nil {
				t.Fatal(err)
			}
			code, out, errOut := run("run", "log", "--root", root, "--json")
			if code != 0 {
				t.Fatalf("run log exit = %d: %s", code, errOut)
			}
			var doc struct {
				Data []struct {
					ID       string `json:"id"`
					ExitCode int    `json:"exit_code"`
				} `json:"data"`
			}
			if err := json.Unmarshal([]byte(out), &doc); err != nil {
				t.Fatalf("run log JSON: %v\n%s", err, out)
			}
			if len(doc.Data) != 1 || !strings.Contains(stderr, doc.Data[0].ID) {
				t.Fatalf("stored runs = %+v, want the one run named on stderr:\n%s", doc.Data, stderr)
			}
			if doc.Data[0].ExitCode != 3 {
				t.Errorf("stored exit = %d, want the child's 3", doc.Data[0].ExitCode)
			}
		})
	}
}
