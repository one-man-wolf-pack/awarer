package acceptance

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSafeHumanEvidenceRenderingCheckpointMessageAndJSON(t *testing.T) {
	root := t.TempDir()
	if code, _, stderr := awa(t, root, "init"); code != 0 {
		t.Fatalf("init exit = %d, stderr = %q", code, stderr)
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Message combines quotes, literal "\n", real newline, TAB, ANSI ESC, explicit bidi,
	// ordinary Unicode, and ZWJ (non-bidi formatting).
	msg := "say \"hi\" literal\\n\t\x1b[31m\u202eпривет 👨‍👩‍👧\nsecond\rline"
	code, cpOut, stderr := awa(t, root, "checkpoint", "-m", msg)
	if code != 0 {
		t.Fatalf("checkpoint exit = %d, stderr = %q", code, stderr)
	}
	if strings.ContainsAny(cpOut, "\t\r\x1b\u202e") {
		t.Fatalf("checkpoint human output leaked raw control/bidi: %q", cpOut)
	}
	if !strings.Contains(cpOut, `message:    say "hi" literal\n\t\x1b[31m\u202eпривет 👨‍👩‍👧`) {
		t.Errorf("checkpoint output missing expected escaped message:\n%s", cpOut)
	}

	// log, log --oneline, log -1 (full without shortening), log --all, status
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"log", []string{"log"}, `say "hi" literal\n\t\x1b[31m\u202eпривет 👨‍👩‍👧`},
		{"log oneline", []string{"log", "--oneline"}, `say "hi" literal\n\t\x1b[31m\u202eпривет 👨‍👩‍👧`},
		{"log -1 full", []string{"log", "-1"}, `message:    say "hi" literal\n\t\x1b[31m\u202eпривет 👨‍👩‍👧\nsecond\rline`},
		{"log --all", []string{"log", "--all"}, `"say \"hi\" literal\\n\t\x1b[31m\u202eпривет 👨‍👩‍👧"`},
		{"status", []string{"status"}, `"say \"hi\" literal\\n\t\x1b[31m\u202eпривет 👨‍👩‍👧"`},
	} {
		code, out, errOut := awa(t, root, tc.args...)
		if code != 0 {
			t.Fatalf("%s exit = %d, stderr = %q", tc.name, code, errOut)
		}
		if strings.ContainsAny(out, "\t\r\x1b\u202e") {
			t.Fatalf("%s leaked raw control/bidi: %q", tc.name, out)
		}
		if !strings.Contains(out, tc.want) {
			t.Errorf("%s output missing %q:\n%s", tc.name, tc.want, out)
		}
	}

	// log --json must preserve the exact stored message unchanged.
	code, jOut, errOut := awa(t, root, "log", "--json")
	if code != 0 {
		t.Fatalf("log --json exit = %d, stderr = %q", code, errOut)
	}
	var logEnv struct {
		Data struct {
			Checkpoints []struct {
				Message string `json:"message"`
			} `json:"checkpoints"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(jOut), &logEnv); err != nil {
		t.Fatalf("unmarshal log --json: %v", err)
	}
	if len(logEnv.Data.Checkpoints) != 1 || logEnv.Data.Checkpoints[0].Message != msg {
		t.Fatalf("log --json message = %q, want exact %q", logEnv.Data.Checkpoints[0].Message, msg)
	}
}

func TestSafeHumanEvidenceRenderingPathsDiffRestoreAndRunCWD(t *testing.T) {
	root := t.TempDir()
	if code, _, stderr := awa(t, root, "init"); code != 0 {
		t.Fatalf("init exit = %d, stderr = %q", code, stderr)
	}

	// Host-creatable special filename: Unicode + explicit bidi on all platforms,
	// plus newline/TAB/ESC on Unix where the filesystem allows them.
	specialName := "note_\u202ebidi_👨‍👩‍👧.txt"
	wantEscapedName := `note_\u202ebidi_👨‍👩‍👧.txt`
	if runtime.GOOS != "windows" {
		specialName = "note_\nforged\t\x1b[31m\u202e_👨‍👩‍👧.txt"
		wantEscapedName = `note_\nforged\t\x1b[31m\u202e_👨‍👩‍👧.txt`
	}
	specialAbs := filepath.Join(root, specialName)
	origContent := "hello\t\x1b[32mraw\u202e\n"
	if err := os.WriteFile(specialAbs, []byte(origContent), 0o644); err != nil {
		t.Fatalf("write special file: %v", err)
	}
	if code, _, stderr := awa(t, root, "checkpoint", "-m", "base"); code != 0 {
		t.Fatalf("checkpoint exit = %d, stderr = %q", code, stderr)
	}

	// Modify special file with raw control/bidi bytes inside content (hunk must stay verbatim).
	modContent := "changed\t\x1b[33mraw\u202e\n"
	if err := os.WriteFile(specialAbs, []byte(modContent), 0o644); err != nil {
		t.Fatalf("modify special file: %v", err)
	}

	// 1. changes default and --name-only
	code, chOut, chErr := awa(t, root, "changes")
	if code != 0 {
		t.Fatalf("changes exit = %d, stderr = %q", code, chErr)
	}
	if strings.ContainsAny(chOut, "\t\x1b\u202e") {
		t.Fatalf("changes leaked raw control/bidi: %q", chOut)
	}
	if !strings.Contains(chOut, "M "+wantEscapedName) {
		t.Errorf("changes missing escaped row:\n%s", chOut)
	}

	code, nameOut, nameErr := awa(t, root, "changes", "--name-only")
	if code != 0 {
		t.Fatalf("changes --name-only exit = %d, stderr = %q", code, nameErr)
	}
	if nameOut != wantEscapedName+"\n" {
		t.Errorf("changes --name-only stdout = %q, want %q", nameOut, wantEscapedName+"\n")
	}
	if nameErr != "" {
		t.Errorf("changes --name-only unexpected stderr: %q", nameErr)
	}

	// changes --json must carry the exact path.
	code, chJSON, chJErr := awa(t, root, "changes", "--json")
	if code != 0 {
		t.Fatalf("changes --json exit = %d, stderr = %q", code, chJErr)
	}
	var chEnv struct {
		Data struct {
			Changes []struct {
				NewPath string `json:"new_path"`
			} `json:"changes"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(chJSON), &chEnv); err != nil {
		t.Fatalf("unmarshal changes --json: %v", err)
	}
	if len(chEnv.Data.Changes) != 1 || chEnv.Data.Changes[0].NewPath != specialName {
		t.Fatalf("changes --json new_path = %+v, want %q", chEnv.Data.Changes, specialName)
	}

	// 2. diff human: headers escaped, hunks verbatim; diff --json keeps exact path & diff text.
	code, diffOut, diffErr := awa(t, root, "diff")
	if code != 0 {
		t.Fatalf("diff exit = %d, stderr = %q", code, diffErr)
	}
	if !strings.Contains(diffOut, "diff "+wantEscapedName+"\n--- "+wantEscapedName+"\n+++ "+wantEscapedName+"\n@@ ") {
		t.Errorf("diff headers not escaped as expected:\n%q", diffOut)
	}
	if !strings.Contains(diffOut, "-"+origContent) || !strings.Contains(diffOut, "+"+modContent) {
		t.Errorf("diff hunk content was not preserved verbatim:\n%q", diffOut)
	}

	code, diffJSON, diffJErr := awa(t, root, "diff", "--json")
	if code != 0 {
		t.Fatalf("diff --json exit = %d, stderr = %q", code, diffJErr)
	}
	var diffEnv struct {
		Data struct {
			Files []struct {
				NewPath string `json:"new_path"`
				Diff    string `json:"diff"`
			} `json:"files"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(diffJSON), &diffEnv); err != nil {
		t.Fatalf("unmarshal diff --json: %v", err)
	}
	if len(diffEnv.Data.Files) != 1 || diffEnv.Data.Files[0].NewPath != specialName {
		t.Fatalf("diff --json files = %+v, want exact new_path %q", diffEnv.Data.Files, specialName)
	}
	wantExactHeader := "--- " + specialName + "\n+++ " + specialName + "\n@@ "
	if !strings.HasPrefix(diffEnv.Data.Files[0].Diff, wantExactHeader) ||
		!strings.Contains(diffEnv.Data.Files[0].Diff, "-"+origContent) ||
		!strings.Contains(diffEnv.Data.Files[0].Diff, "+"+modContent) {
		t.Errorf("diff --json diff text did not preserve exact headers and hunks:\n%q", diffEnv.Data.Files[0].Diff)
	}

	// 3. restore preview & apply: escaped selection display, exact path selection restores the file.
	code, prevOut, prevErr := awa(t, root, "restore", "latest", "--", specialName)
	if code != 0 {
		t.Fatalf("restore preview exit = %d, stderr = %q", code, prevErr)
	}
	if !strings.Contains(prevOut, "selection: "+wantEscapedName+"\n") {
		t.Errorf("restore preview selection not escaped:\n%s", prevOut)
	}

	code, applyOut, applyErr := awa(t, root, "restore", "--apply", "latest", "--", specialName)
	if code != 0 {
		t.Fatalf("restore --apply exit = %d, stderr = %q", code, applyErr)
	}
	if !strings.Contains(applyOut, "selection: "+wantEscapedName+"\n") {
		t.Errorf("restore apply selection not escaped:\n%s", applyOut)
	}
	restoredBytes, err := os.ReadFile(specialAbs)
	if err != nil {
		t.Fatalf("read restored file: %v", err)
	}
	if string(restoredBytes) != origContent {
		t.Errorf("restored content = %q, want %q", string(restoredBytes), origContent)
	}

	// 4. awa run --cwd in a directory with special characters: footer, run ls, run show
	// escape cwd, run show --stdout keeps raw captured bytes, and --json keeps exact cwd.
	cwdName := "sub_\u202ebidi_👨‍👩‍👧"
	wantEscapedCWD := `sub_\u202ebidi_👨‍👩‍👧`
	if runtime.GOOS != "windows" {
		cwdName = "sub_\n\x1b[31m\u202e_👨‍👩‍👧"
		wantEscapedCWD = `sub_\n\x1b[31m\u202e_👨‍👩‍👧`
	}
	if err := os.MkdirAll(filepath.Join(root, cwdName), 0o755); err != nil {
		t.Fatalf("mkdir cwd: %v", err)
	}
	// Run a helper command that emits raw ANSI ESC + bidi to stdout.
	rawChildOut := "child\x1b[34mraw\u202e\n"
	var runArgs []string
	if runtime.GOOS == "windows" {
		runArgs = []string{"run", "--stdin", "null", "--cwd", cwdName, "--", "cmd", "/c", "echo " + strings.TrimSuffix(rawChildOut, "\n")}
	} else {
		runArgs = []string{"run", "--stdin", "null", "--cwd", cwdName, "--", "printf", "%s", rawChildOut}
	}
	code, _, runErr := awa(t, root, runArgs...)
	if code != 0 {
		t.Fatalf("awa run exit = %d, stderr = %q", code, runErr)
	}
	if !strings.Contains(runErr, "cwd="+wantEscapedCWD) {
		t.Errorf("run footer cwd not escaped:\n%s", runErr)
	}

	code, lsOut, lsErr := awa(t, root, "run", "ls", "--all")
	if code != 0 {
		t.Fatalf("run ls exit = %d, stderr = %q", code, lsErr)
	}
	if strings.ContainsAny(lsOut, "\x1b\u202e") || !strings.Contains(lsOut, "cwd="+wantEscapedCWD) {
		t.Errorf("run ls cwd not escaped:\n%q", lsOut)
	}

	code, showOut, showErr := awa(t, root, "run", "show", "--last")
	if code != 0 {
		t.Fatalf("run show exit = %d, stderr = %q", code, showErr)
	}
	if strings.ContainsAny(showOut, "\x1b\u202e") || !strings.Contains(showOut, "cwd:       "+wantEscapedCWD) {
		t.Errorf("run show cwd not escaped:\n%q", showOut)
	}

	// Raw captured output retrieval must never escape child bytes.
	if runtime.GOOS != "windows" {
		code, rawOut, rawErr := awa(t, root, "run", "show", "--last", "--stdout")
		if code != 0 {
			t.Fatalf("run show --stdout exit = %d, stderr = %q", code, rawErr)
		}
		if rawOut != rawChildOut {
			t.Errorf("run show --stdout = %q, want verbatim %q", rawOut, rawChildOut)
		}
	}

	// run show --json must preserve exact cwd.
	code, showJSON, showJErr := awa(t, root, "run", "show", "--last", "--json")
	if code != 0 {
		t.Fatalf("run show --json exit = %d, stderr = %q", code, showJErr)
	}
	var showEnv struct {
		Data struct {
			Run struct {
				CWD string `json:"cwd"`
			} `json:"run"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(showJSON), &showEnv); err != nil {
		t.Fatalf("unmarshal run show --json: %v", err)
	}
	if showEnv.Data.Run.CWD != cwdName {
		t.Errorf("run show --json run.cwd = %q, want exact %q", showEnv.Data.Run.CWD, cwdName)
	}
}
