package acceptance

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type followUpStatus struct {
	Data struct {
		RunCache struct {
			Recorded int `json:"recorded"`
		} `json:"run_cache"`
		Checkpoints struct {
			Recorded int `json:"recorded"`
		} `json:"checkpoints"`
		Review struct {
			Next []struct {
				Kind    string   `json:"kind"`
				Argv    []string `json:"argv"`
				Display string   `json:"display"`
			} `json:"next"`
		} `json:"review"`
	} `json:"data"`
}

func followUpStatusJSON(t *testing.T, dir string, args ...string) followUpStatus {
	t.Helper()
	code, stdout, stderr := awa(t, dir, append([]string{"status", "--json"}, args...)...)
	if code != 0 {
		t.Fatalf("status --json exit = %d: %s", code, stderr)
	}
	var doc followUpStatus
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("status --json: %v\n%s", err, stdout)
	}
	return doc
}

// Executing every typed status action exactly as printed, from a subdirectory with a
// space and with a relative --root, reaches the named action in the right project: the
// first checkpoint is the bare no-message form, the dirty review reports the real change
// in a project with no src/, and nothing runs or explains an unnamed command.
func TestStatusActionsExecuteAsWritten(t *testing.T) {
	root := initProject(t)
	write(t, root, "a.txt", "one\n")
	sub := filepath.Join(root, "dir with space")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	exec1 := func(argv []string) (int, string, string) {
		t.Helper()
		if len(argv) == 0 || argv[0] != "awa" {
			t.Fatalf("action argv %q does not start with awa", argv)
		}
		return awa(t, sub, argv[1:]...)
	}
	noPlaceholders := func(doc followUpStatus) {
		t.Helper()
		for _, n := range doc.Data.Review.Next {
			for _, a := range n.Argv {
				if strings.ContainsAny(a, "<>") || strings.HasPrefix(a, "src") {
					t.Errorf("action %+v carries a placeholder or fabricated path", n)
				}
			}
			if !strings.HasPrefix(n.Display, strings.Join(n.Argv, " ")) {
				t.Errorf("display %q does not print argv %q", n.Display, n.Argv)
			}
			if n.Kind == "run-explain" || n.Kind == "run-record" || n.Kind == "diff-path" {
				t.Errorf("status suggested an action it has no operands for: %+v", n)
			}
		}
	}

	// No checkpoint: the action is the bare checkpoint for the supplied root.
	doc := followUpStatusJSON(t, sub, "--root", "..")
	noPlaceholders(doc)
	var created bool
	for _, n := range doc.Data.Review.Next {
		if n.Kind == "create-checkpoint" {
			created = true
			if code, _, stderr := exec1(n.Argv); code != 0 {
				t.Fatalf("%q exit = %d: %s", n.Argv, code, stderr)
			}
		}
	}
	if !created {
		t.Fatalf("no create-checkpoint action: %+v", doc.Data.Review.Next)
	}
	if code, stdout, _ := awa(t, root, "log", "-n", "1"); code != 0 || strings.Contains(stdout, "<") {
		t.Errorf("the created checkpoint carries an invented message:\n%s", stdout)
	}

	// Dirty, no src/: every action executes and the review names a.txt.
	write(t, root, "a.txt", "two\n")
	doc = followUpStatusJSON(t, sub, "--root", "..")
	noPlaceholders(doc)
	var reviewed bool
	for _, n := range doc.Data.Review.Next {
		code, stdout, stderr := exec1(n.Argv)
		if code != 0 {
			t.Errorf("%q exit = %d: %s", n.Argv, code, stderr)
		}
		if n.Kind == "changes-stat" {
			reviewed = true
			if !strings.Contains(stdout, "1 changed: 0 added, 1 modified") {
				t.Errorf("%q did not report the real change:\n%s", n.Argv, stdout)
			}
		}
	}
	if !reviewed {
		t.Errorf("dirty project lacks the changes-stat action: %+v", doc.Data.Review.Next)
	}
	after := followUpStatusJSON(t, root)
	if after.Data.RunCache.Recorded != 0 || after.Data.Checkpoints.Recorded != 1 {
		t.Errorf("executing the actions recorded runs %d / checkpoints %d, want 0 / 1",
			after.Data.RunCache.Recorded, after.Data.Checkpoints.Recorded)
	}
}

// An empty shell substitution in command position fails with a usage error and runs
// nothing — before an option and before a real command — while bare and explicit
// status agree and an empty wrapped argument still reaches the child.
func TestEmptyCommandSubstitutionIsUsageError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("exercises POSIX shell substitution")
	}
	root := initProject(t)
	for _, script := range []string{`"$AWA" "$EMPTY" --json`, `"$AWA" "$EMPTY" checkpoint -m x`} {
		cmd := exec.Command("sh", "-c", script)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "AWA="+awaBinary(), "EMPTY=")
		var out, errb strings.Builder
		cmd.Stdout, cmd.Stderr = &out, &errb
		err := cmd.Run()
		ee, ok := err.(*exec.ExitError)
		if !ok || ee.ExitCode() != 2 || out.Len() != 0 || !strings.Contains(errb.String(), "empty command argument") {
			t.Errorf("%s: err = %v, stdout = %q, stderr = %q", script, err, out.String(), errb.String())
		}
	}
	if doc := followUpStatusJSON(t, root); doc.Data.Checkpoints.Recorded != 0 {
		t.Errorf("an empty command created %d checkpoint(s)", doc.Data.Checkpoints.Recorded)
	}
	_, bare, _ := awa(t, root, "--json")
	_, explicit, _ := awa(t, root, "status", "--json")
	if bare != explicit {
		t.Errorf("bare and explicit status differ:\n%s\n---\n%s", bare, explicit)
	}
	code, stdout, stderr := awa(t, root, "run", "--record", "--", "sh", "-c", `printf '[%s]' "$1"`, "sh", "")
	if code != 0 || !strings.Contains(stdout, "[]") {
		t.Errorf("empty wrapped argument: exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
}
