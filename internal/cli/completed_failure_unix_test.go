//go:build !windows

package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRealDescriptorWriteFailureIsAnAwaFailure is the native witness for output
// delivery: stdout is a real descriptor that refuses writes (the null device opened
// read-only, so every write fails with EBADF). A captured run's live output and its
// replay are awa-owned writes, so each fails as awa's 1 and names the completed run.
// An uncaptured run hands that descriptor to the child, whose own failed writes awa
// never sees, so it keeps the child's exit rather than inferring a failure.
func TestRealDescriptorWriteFailureIsAnAwaFailure(t *testing.T) {
	stdout, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stdout.Close() }()
	runOn := func(args ...string) (int, string) {
		var errBuf bytes.Buffer
		code := Run(context.Background(), args, stdout, &errBuf)
		return code, errBuf.String()
	}

	root := initProject(t)
	cmd := childLines(t)
	for _, step := range []struct{ name, want string }{
		{"fresh", "the command ran and exited 0; run "},
		{"replay", "was replayed from the cache with its recorded exit 0"},
	} {
		code, stderr := runOn(append(runArgs(root, ""), cmd...)...)
		if code != int(ExitGenericError) {
			t.Fatalf("%s: exit = %d, want 1\nstderr: %s", step.name, code, stderr)
		}
		for _, want := range []string{"displaying the command's output failed", "bad file descriptor", step.want} {
			if !strings.Contains(stderr, want) {
				t.Errorf("%s: stderr missing %q:\n%s", step.name, want, stderr)
			}
		}
	}

	if err := os.WriteFile(filepath.Join(root, "awa.toml"), []byte("[run]\ncapture_output = false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, stderr := runOn(append(runArgs(root, ""), child(t, "out", "unseen", "exit", "3")...)...)
	if code != 3 || strings.Contains(stderr, "displaying the command's output failed") {
		t.Errorf("uncaptured run: exit %d, want the child's 3 with no awa-side delivery claim:\n%s", code, stderr)
	}
}
