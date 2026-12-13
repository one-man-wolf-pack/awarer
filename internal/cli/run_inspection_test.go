package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// seedRun records one run of argv in root and returns its full id.
func seedRun(t *testing.T, root string, argv []string) string {
	t.Helper()
	code, js, stderr := run(append([]string{"run", "--root", root, "--cwd", root, "--json", "--"}, argv...)...)
	if code != 0 {
		t.Fatalf("seed run exit = %d, stderr = %q", code, stderr)
	}
	var doc struct {
		Run struct {
			ID string `json:"id"`
		} `json:"run"`
	}
	decodeEnvelope(t, js, &doc)
	if doc.Run.ID == "" {
		t.Fatalf("seed run has no id: %s", js)
	}
	return doc.Run.ID
}

// overwriteRunFile replaces one file of a stored run's entry directory.
func overwriteRunFile(t *testing.T, root, id, name, content string) {
	t.Helper()
	p := filepath.Join(root, ".awa", "runs", "entries", id[:2], id, name)
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatalf("chmod %s: %v", name, err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("overwrite %s: %v", name, err)
	}
}

// TestRunShowOutsideProjectIsNotFound pins that run show keeps project discovery's
// not-found classification: exit 3 with empty stdout in human and JSON modes, never a
// generic failure and never a successful provider document.
func TestRunShowOutsideProjectIsNotFound(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, mode := range [][]string{nil, {"--json"}} {
		code, stdout, stderr := run(append([]string{"run", "show", "0123abcd"}, mode...)...)
		if code != int(ExitNotFound) {
			t.Errorf("%v: exit = %d, want %d; stderr = %q", mode, code, ExitNotFound, stderr)
		}
		if stdout != "" {
			t.Errorf("%v: stdout = %q, want empty", mode, stdout)
		}
		if !strings.Contains(stderr, "not an awa project") {
			t.Errorf("%v: stderr = %q, want the discovery diagnostic", mode, stderr)
		}
	}
}

// TestRunShowFailureClassesStayDistinct checks a valid unmatched reference against
// the failures that must not become not-found, and that a readable run stays
// inspectable under an invalid current config.
func TestRunShowFailureClassesStayDistinct(t *testing.T) {
	root := initProject(t)
	id := seedRun(t, root, child(t, "echo", "kept"))

	for _, mode := range [][]string{nil, {"--json"}} {
		code, stdout, stderr := runShow(root, append([]string{"ffffffffffff"}, mode...)...)
		if code != int(ExitNotFound) || stdout != "" {
			t.Errorf("%v unmatched: exit = %d stdout = %q, want %d and empty", mode, code, stdout, ExitNotFound)
		}
		if !strings.Contains(stderr, "run ffffffffffff not found in project "+root) {
			t.Errorf("%v unmatched: stderr = %q, want the id and the searched project", mode, stderr)
		}
	}

	if code, stdout, _ := runShow(root, "zz!"); code != int(ExitUsageError) || stdout != "" {
		t.Errorf("invalid reference: exit = %d stdout = %q, want usage error and empty stdout", code, stdout)
	}

	// Stored-only: an invalid current config does not block a readable record.
	if err := os.WriteFile(filepath.Join(root, "awa.toml"), []byte("[run\nbroken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := run("run", "ls", "--root", root); code != int(ExitConfigError) {
		t.Fatalf("control: run ls under the broken config exit = %d, want %d", code, ExitConfigError)
	}
	if code, stdout, stderr := runShow(root, id, "--json"); code != 0 || !strings.Contains(stdout, id) {
		t.Errorf("readable run under invalid config: exit = %d stderr = %q", code, stderr)
	}

	// Damaged metadata keeps its state-action classification.
	overwriteRunFile(t, root, id, "meta.json", "{ not valid json")
	for _, mode := range [][]string{nil, {"--json"}} {
		code, stdout, stderr := runShow(root, append([]string{id}, mode...)...)
		if code != int(ExitStateActionRequired) || stdout != "" {
			t.Errorf("%v corrupt metadata: exit = %d stdout = %q stderr = %q, want %d and empty stdout",
				mode, code, stdout, stderr, ExitStateActionRequired)
		}
	}
}

// TestRunCorruptReplayPayloadNamesRefresh covers a cached entry whose stored stdout
// fails verification: the run fails loud with exit 5 before executing anything,
// names the record and the --refresh choice without promising repair, leaves the
// evidence intact, and the advised refresh executes afresh while the old record
// stays addressable. Doctor reports the same record as non-repairable with the
// same choices.
func TestRunCorruptReplayPayloadNamesRefresh(t *testing.T) {
	root := initProject(t)
	marker := filepath.Join(t.TempDir(), "executions")
	argv := child(t, "out", "cached", "append", marker, "ran")
	id := seedRun(t, root, argv)
	overwriteRunFile(t, root, id, "stdout.log", "tamper\n")

	executions := func() int {
		b, err := os.ReadFile(marker)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(b), "ran")
	}
	base := []string{"run", "--root", root, "--cwd", root}

	code, stdout, stderr := run(append(append(base, "--"), argv...)...)
	if code != int(ExitStateActionRequired) {
		t.Fatalf("corrupt replay exit = %d, want %d; stderr = %q", code, ExitStateActionRequired, stderr)
	}
	if stdout != "" {
		t.Errorf("corrupt replay stdout = %q, want no replayed bytes", stdout)
	}
	for _, want := range []string{id[:12], "the wrapped command did not run and the record was left in place", "--refresh",
		"does not repair the old record", "awa run rm " + id, "separate destructive choice"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("corrupt replay stderr missing %q:\n%s", want, stderr)
		}
	}
	if strings.Contains(stderr, "nothing was executed") || strings.Contains(stderr, "doctor --repair") {
		t.Errorf("corrupt replay must not promise doctor --repair:\n%s", stderr)
	}

	code, stdout, stderr = run(append(append(base, "--json", "--"), argv...)...)
	if code != int(ExitStateActionRequired) || stdout != "" || !strings.Contains(stderr, "--refresh") {
		t.Errorf("JSON corrupt replay: exit = %d stdout = %q stderr = %q, want 5, empty stdout, refresh guidance", code, stdout, stderr)
	}
	if n := executions(); n != 1 {
		t.Fatalf("child executions = %d after the blocked runs, want only the seed", n)
	}

	// Doctor: the same record, non-repairable, with the choices but no repair promise.
	code, js, _ := run("doctor", "--json", "--root", root)
	if code != int(ExitStateActionRequired) {
		t.Errorf("doctor exit = %d, want %d", code, ExitStateActionRequired)
	}
	var doc struct {
		Findings []struct {
			Code       string `json:"code"`
			Subject    string `json:"subject"`
			Message    string `json:"message"`
			Repairable bool   `json:"repairable"`
		} `json:"findings"`
	}
	decodeEnvelope(t, js, &doc)
	found := false
	for _, f := range doc.Findings {
		if f.Code != "run-payload-corrupt" {
			continue
		}
		found = true
		if f.Repairable || !strings.Contains(f.Message, "--refresh") ||
			!strings.Contains(f.Message, "doctor --repair cannot fix it") ||
			!strings.Contains(f.Message, "without running the wrapped command") || !strings.Contains(f.Message, "awa run rm "+id) {
			t.Errorf("payload finding = %+v", f)
		}
	}
	if !found {
		t.Fatalf("doctor reported no run-payload-corrupt finding: %s", js)
	}
	if code, _, _ := run("doctor", "--repair", "--root", root); code != int(ExitStateActionRequired) {
		t.Errorf("doctor --repair exit = %d, want it to stay %d", code, ExitStateActionRequired)
	}

	// The advised action executes afresh and leaves the old record readable.
	code, stdout, stderr = run(append(append(base, "--refresh", "--"), argv...)...)
	if code != 0 || stdout != "cached\n" {
		t.Fatalf("refresh exit = %d stdout = %q stderr = %q", code, stdout, stderr)
	}
	if n := executions(); n != 2 {
		t.Errorf("child executions = %d after refresh, want 2", n)
	}
	if code, _, stderr := runShow(root, id, "--meta"); code != 0 {
		t.Errorf("old record after refresh: exit = %d stderr = %q", code, stderr)
	}
}

// TestRunLsHumanDisclosesCorruptCount pins the plain human listing's disclosure of
// the windowed corrupt-metadata count the JSON carries, with no duplicate under --all
// (where each record is a row) or --near.
func TestRunLsHumanDisclosesCorruptCount(t *testing.T) {
	root := initProject(t)
	id := seedRun(t, root, child(t, "echo", "one"))
	seedRun(t, root, child(t, "echo", "two"))
	const warning = "warning: 1 stored run(s) skipped due to corrupt metadata"

	if _, _, stderr := run("run", "ls", "--root", root); strings.Contains(stderr, "corrupt") {
		t.Errorf("zero corrupt count warned: %q", stderr)
	}

	overwriteRunFile(t, root, id, "meta.json", "{ not valid json")
	_, js, _ := run("run", "ls", "--json", "--root", root)
	var doc struct {
		Corrupt int `json:"corrupt"`
	}
	decodeEnvelope(t, js, &doc)
	if doc.Corrupt != 1 {
		t.Fatalf("JSON corrupt = %d, want 1", doc.Corrupt)
	}

	for _, tc := range []struct {
		args []string
		want int
	}{{nil, 1}, {[]string{"--near"}, 1}, {[]string{"--all"}, 0}} {
		code, stdout, stderr := run(append([]string{"run", "ls", "--root", root}, tc.args...)...)
		if code != 0 {
			t.Fatalf("%v: exit = %d stderr = %q", tc.args, code, stderr)
		}
		if got := strings.Count(stderr, warning); got != tc.want {
			t.Errorf("%v: corrupt warnings = %d, want %d\nstderr: %s", tc.args, got, tc.want, stderr)
		}
		if len(tc.args) > 0 && tc.args[0] == "--all" && !strings.Contains(stdout, "[corrupt metadata]") {
			t.Errorf("--all: corrupt row missing:\n%s", stdout)
		}
	}
}

// TestRunCorruptMetadataGetsNoReplayHint keeps the --refresh guidance specific to
// payload corruption: a cached entry whose metadata is damaged still fails loud with
// exit 5, but without the replay-payload choices.
func TestRunCorruptMetadataGetsNoReplayHint(t *testing.T) {
	root := initProject(t)
	argv := child(t, "echo", "cached")
	id := seedRun(t, root, argv)
	overwriteRunFile(t, root, id, "meta.json", "{ not valid json")

	code, stdout, stderr := run(append([]string{"run", "--root", root, "--cwd", root, "--"}, argv...)...)
	if code != int(ExitStateActionRequired) || stdout != "" {
		t.Fatalf("corrupt metadata run: exit = %d stdout = %q stderr = %q, want %d and empty stdout",
			code, stdout, stderr, ExitStateActionRequired)
	}
	if strings.Contains(stderr, "--refresh") || strings.Contains(stderr, "awa run rm") {
		t.Errorf("non-payload corruption got the replay-payload guidance:\n%s", stderr)
	}
}
