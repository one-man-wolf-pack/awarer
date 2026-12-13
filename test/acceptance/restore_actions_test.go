package acceptance

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The follow-up commands a restore report prints are only worth printing if pasting
// them works: these scenarios read each suggested line back out of the built binary's
// output and execute it as a new invocation from the same directory, then check what it
// actually did to the worktree.

// emittedCommand returns the command on the report line labelled label ("apply",
// "undo", "inspect"), without its trailing comment. It fails when the line is absent
// or is not a runnable awa command.
func emittedCommand(t *testing.T, out, label string) string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		rest, ok := strings.CutPrefix(line, label+":")
		if !ok {
			continue
		}
		cmd := strings.TrimSpace(rest)
		if strings.Contains(cmd, "#") {
			t.Fatalf("%s line carries an inline comment a shell would pass as arguments: %q", label, line)
		}
		if !strings.HasPrefix(cmd, "awa ") {
			t.Fatalf("%s line is not a runnable command: %q", label, line)
		}
		return cmd
	}
	t.Fatalf("report has no %s line:\n%s", label, out)
	return ""
}

// shellFields splits a printed command the way a POSIX shell would for the forms the
// renderer emits: bare words and single-quoted words, a literal quote being written as the sequence
// quote, backslash, quote, quote.
//
// On Windows a printed command holds only arguments that need no quoting in any
// ordinary shell, so it splits on spaces alone and a backslash is a literal.
func shellFields(t *testing.T, cmd string) []string {
	t.Helper()
	if runtime.GOOS == "windows" {
		if strings.ContainsAny(cmd, "'\"") {
			t.Fatalf("a Windows command carries shell quoting: %q", cmd)
		}
		return strings.Fields(cmd)
	}
	var fields []string
	var cur strings.Builder
	inWord, quoted := false, false
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch {
		case quoted:
			if c == '\'' {
				quoted = false
			} else {
				cur.WriteByte(c)
			}
		case c == '\'':
			quoted, inWord = true, true
		case c == '\\' && i+1 < len(cmd):
			i++
			cur.WriteByte(cmd[i])
			inWord = true
		case c == ' ':
			if inWord {
				fields = append(fields, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteByte(c)
			inWord = true
		}
	}
	if quoted {
		t.Fatalf("unterminated quote in %q", cmd)
	}
	if inWord {
		fields = append(fields, cur.String())
	}
	return fields
}

// runEmitted executes a printed awa command from dir and returns its result.
func runEmitted(t *testing.T, dir, cmd string) (int, string, string) {
	t.Helper()
	fields := shellFields(t, cmd)
	if len(fields) == 0 || fields[0] != "awa" {
		t.Fatalf("not an awa command: %q", cmd)
	}
	return awa(t, dir, fields[1:]...)
}

func requireContent(t *testing.T, root string, want map[string]string) {
	t.Helper()
	for rel, content := range want {
		if content == "" {
			if existsAt(root, rel) {
				t.Errorf("%s exists, want it absent", rel)
			}
			continue
		}
		if !existsAt(root, rel) {
			t.Errorf("%s is absent, want %q", rel, content)
			continue
		}
		if got := readAt(t, root, rel); got != content {
			t.Errorf("%s = %q, want %q", rel, got, content)
		}
	}
}

func TestRestoreCopiedAllApplyAndUndoActAsPreviewed(t *testing.T) {
	root := initProject(t)
	writeAt(t, root, ".awaignore", "notes.txt\n")
	writeAt(t, root, "a.txt", "a1\n")
	writeAt(t, root, "b.txt", "b1\n")
	writeAt(t, root, "dir/c.txt", "c1\n")
	id := checkpointID(t, root)

	writeAt(t, root, "a.txt", "a2\n")
	if err := os.Remove(filepath.Join(root, "b.txt")); err != nil {
		t.Fatal(err)
	}
	writeAt(t, root, "created.txt", "made after the checkpoint\n")
	writeAt(t, root, "notes.txt", "local scratch\n")
	dirty := map[string]string{"a.txt": "a2\n", "b.txt": "", "created.txt": "made after the checkpoint\n", "dir/c.txt": "c1\n", "notes.txt": "local scratch\n"}

	// Previewed through the moving reference; every suggestion names the id.
	code, preview, previewErr := awa(t, root, "restore", "--all", "latest")
	if code != 0 {
		t.Fatalf("preview exit = %d, stderr = %q", code, previewErr)
	}
	inspect := emittedCommand(t, preview, "inspect")
	apply := emittedCommand(t, preview, "apply")
	if strings.Index(preview, "inspect:") > strings.Index(preview, "apply:") {
		t.Errorf("inspection is not offered before apply:\n%s", preview)
	}
	if want := "awa restore --apply --all " + id; apply != want {
		t.Errorf("apply = %q, want %q", apply, want)
	}
	if want := "awa changes " + id + "..now"; inspect != want {
		t.Errorf("inspect = %q, want %q (no --all: that is not a comparison flag)", inspect, want)
	}
	if !strings.Contains(previewErr, "restore would delete 1 path(s) the source proves absent") {
		t.Errorf("preview does not disclose the deletion of the file created after the source: %q", previewErr)
	}

	// The inspection is evidence, and running it changes nothing.
	before := snapshot(t, root)
	icode, iout, ierr := runEmitted(t, root, inspect)
	if icode != 0 || !strings.Contains(iout, "created.txt") {
		t.Fatalf("inspect exit = %d, stdout = %q, stderr = %q; want the created file listed", icode, iout, ierr)
	}
	if after := snapshot(t, root); after != before {
		t.Errorf("the inspection mutated the worktree")
	}
	requireContent(t, root, dirty)

	acode, applied, aerr := runEmitted(t, root, apply)
	if acode != 0 {
		t.Fatalf("copied apply exit = %d, stdout = %q, stderr = %q", acode, applied, aerr)
	}
	requireContent(t, root, map[string]string{"a.txt": "a1\n", "b.txt": "b1\n", "created.txt": "", "dir/c.txt": "c1\n", "notes.txt": "local scratch\n"})

	undo := emittedCommand(t, applied, "undo")
	if !strings.HasPrefix(undo, "awa restore --apply --all restore:") || !strings.HasSuffix(undo, ":before") {
		t.Errorf("undo = %q, want an --all restore from the recovery observation", undo)
	}
	ucode, uout, uerr := runEmitted(t, root, undo)
	if ucode != 0 {
		t.Fatalf("copied undo exit = %d, stdout = %q, stderr = %q", ucode, uout, uerr)
	}
	// The recovered bytes come back, the restore's own create is removed again, and
	// nothing the recovery observation did not cover is touched.
	requireContent(t, root, dirty)
}

// TestRestoreCopiedActionsFromASubdirectorySelectTheSamePaths prepares decoys at the
// spellings a root-relative suggestion would reach when pasted in sub/: sub/sub/x.txt
// for "sub/x.txt" and sub/y.txt for "y.txt". Only the selected paths may change.
func TestRestoreCopiedActionsFromASubdirectorySelectTheSamePaths(t *testing.T) {
	root := initProject(t)
	for _, rel := range []string{"sub/x.txt", "y.txt", "sub/sub/x.txt", "sub/y.txt"} {
		writeAt(t, root, rel, "v1\n")
	}
	id := checkpointID(t, root)
	for _, rel := range []string{"sub/x.txt", "y.txt", "sub/sub/x.txt", "sub/y.txt"} {
		writeAt(t, root, rel, "v2\n")
	}
	sub := filepath.Join(root, "sub")

	code, preview, stderr := awa(t, sub, "restore", id, "--", "x.txt", "../y.txt")
	if code != 0 {
		t.Fatalf("preview exit = %d, stderr = %q", code, stderr)
	}
	apply := emittedCommand(t, preview, "apply")
	if want := "awa restore --apply " + id + " -- x.txt ../y.txt"; apply != want {
		t.Errorf("apply = %q, want %q", apply, want)
	}
	icode, iout, _ := runEmitted(t, sub, emittedCommand(t, preview, "inspect"))
	if icode != 0 || !strings.Contains(iout, "sub/x.txt") || !strings.Contains(iout, "y.txt") || strings.Contains(iout, "sub/sub/x.txt") || strings.Contains(iout, "sub/y.txt") {
		t.Errorf("inspect from sub/ exit = %d compared the wrong paths:\n%s", icode, iout)
	}

	acode, applied, aerr := runEmitted(t, sub, apply)
	if acode != 0 {
		t.Fatalf("copied apply exit = %d, stdout = %q, stderr = %q", acode, applied, aerr)
	}
	requireContent(t, root, map[string]string{"sub/x.txt": "v1\n", "y.txt": "v1\n", "sub/sub/x.txt": "v2\n", "sub/y.txt": "v2\n"})

	ucode, uout, uerr := runEmitted(t, sub, emittedCommand(t, applied, "undo"))
	if ucode != 0 {
		t.Fatalf("copied undo exit = %d, stdout = %q, stderr = %q", ucode, uout, uerr)
	}
	requireContent(t, root, map[string]string{"sub/x.txt": "v2\n", "y.txt": "v2\n", "sub/sub/x.txt": "v2\n", "sub/y.txt": "v2\n"})
}

// TestRestoreCopiedActionsKeepProjectAndObservationOverrides runs from outside the
// project, where a suggestion without --root could not even find it.
func TestRestoreCopiedActionsKeepProjectAndObservationOverrides(t *testing.T) {
	root := initProject(t)
	writeAt(t, root, "a.txt", "a1\n")
	id := checkpointID(t, root)
	writeAt(t, root, "a.txt", "a2\n")
	outside := t.TempDir()
	writeAt(t, outside, "alt.toml", "# an explicit, otherwise default configuration\n")

	code, preview, stderr := awa(t, outside, "--root", root, "--config", "alt.toml", "--strict", "restore", id, "--", filepath.Join(root, "a.txt"))
	if code != 0 {
		t.Fatalf("preview exit = %d, stderr = %q", code, stderr)
	}
	apply := emittedCommand(t, preview, "apply")
	inspect := emittedCommand(t, preview, "inspect")
	for _, cmd := range []string{apply, inspect} {
		fields := shellFields(t, cmd)
		joined := strings.Join(fields, "\x00")
		for _, want := range []string{"--root\x00" + root, "--config\x00alt.toml", "--trust-mode\x00strict"} {
			if !strings.Contains(joined, want) {
				t.Errorf("%q does not carry %q", cmd, strings.ReplaceAll(want, "\x00", " "))
			}
		}
	}

	icode, _, ierr := runEmitted(t, outside, inspect)
	if icode != 0 {
		t.Fatalf("copied inspect exit = %d, stderr = %q", icode, ierr)
	}
	acode, applied, aerr := runEmitted(t, outside, apply)
	if acode != 0 {
		t.Fatalf("copied apply exit = %d, stdout = %q, stderr = %q", acode, applied, aerr)
	}
	requireContent(t, root, map[string]string{"a.txt": "a1\n"})
	ucode, _, uerr := runEmitted(t, outside, emittedCommand(t, applied, "undo"))
	if ucode != 0 {
		t.Fatalf("copied undo exit = %d, stderr = %q", ucode, uerr)
	}
	requireContent(t, root, map[string]string{"a.txt": "a2\n"})
}

func TestRestoreBlockedPreviewOffersNoRunnableApply(t *testing.T) {
	root := initProject(t)
	writeAt(t, root, ".awaignore", "/kind-boundary/\n")
	writeAt(t, root, "kind-boundary/child", "hidden\n")
	writeAt(t, root, "a.txt", "a1\n")
	id := checkpointID(t, root)
	if err := os.RemoveAll(filepath.Join(root, "kind-boundary")); err != nil {
		t.Fatal(err)
	}
	writeAt(t, root, "kind-boundary", "admitted file\n")
	writeAt(t, root, "a.txt", "a2\n")

	code, preview, stderr := awa(t, root, "restore", "--all", id)
	if code != 0 {
		t.Fatalf("preview exit = %d, stderr = %q", code, stderr)
	}
	if !strings.Contains(preview, "apply: refused while any operation is blocked") || strings.Contains(preview, "awa restore") {
		t.Errorf("a blocked preview offered a runnable apply:\n%s", preview)
	}
	if !strings.Contains(preview, "inspect: awa changes "+id+"..now") {
		t.Errorf("a blocked preview offers no inspection:\n%s", preview)
	}
}

// TestRestoreCopiedActionForAPathWithASpace is the boundary of the copyable form. On
// Unix the path is a quoted shell word and the printed command runs as previewed; on
// Windows no unquoted spelling exists for every ordinary shell, so the report gives the
// instruction instead of a command.
func TestRestoreCopiedActionForAPathWithASpace(t *testing.T) {
	root := initProject(t)
	writeAt(t, root, "my file.txt", "v1\n")
	id := checkpointID(t, root)
	writeAt(t, root, "my file.txt", "v2\n")

	code, preview, stderr := awa(t, root, "restore", id, "--", "my file.txt")
	if code != 0 {
		t.Fatalf("preview exit = %d, stderr = %q", code, stderr)
	}
	if runtime.GOOS == "windows" {
		for _, label := range []string{"inspect", "apply"} {
			want := label + ": not printed as a command ("
			if !strings.Contains(preview, want) {
				t.Errorf("%s line is not the instruction:\n%s", label, preview)
			}
		}
		if strings.Contains(preview, "awa restore --apply") || strings.Contains(preview, "'") {
			t.Errorf("a Windows preview printed a quoted or runnable command for a spaced path:\n%s", preview)
		}
		return
	}
	acode, applied, aerr := runEmitted(t, root, emittedCommand(t, preview, "apply"))
	if acode != 0 {
		t.Fatalf("copied apply exit = %d, stdout = %q, stderr = %q", acode, applied, aerr)
	}
	requireContent(t, root, map[string]string{"my file.txt": "v1\n"})
}

// TestRestoreCopiedActionForAFlagShapedName keeps "--" and still never prints a
// flag-shaped word on Windows, where PowerShell 5.1 may split it after "--": the name
// is spelled dot-relative there. Either spelling must select the same file.
func TestRestoreCopiedActionForAFlagShapedName(t *testing.T) {
	root := initProject(t)
	writeAt(t, root, "-a.txt", "v1\n")
	writeAt(t, root, "a.txt", "decoy\n")
	id := checkpointID(t, root)
	writeAt(t, root, "-a.txt", "v2\n")
	writeAt(t, root, "a.txt", "decoy changed\n")

	code, preview, stderr := awa(t, root, "restore", id, "--", "-a.txt")
	if code != 0 {
		t.Fatalf("preview exit = %d, stderr = %q", code, stderr)
	}
	apply := emittedCommand(t, preview, "apply")
	want := "awa restore --apply " + id + " -- -a.txt"
	if runtime.GOOS == "windows" {
		want = "awa restore --apply " + id + " -- ./-a.txt"
	}
	if apply != want {
		t.Errorf("apply = %q, want %q", apply, want)
	}
	acode, applied, aerr := runEmitted(t, root, apply)
	if acode != 0 {
		t.Fatalf("copied apply exit = %d, stdout = %q, stderr = %q", acode, applied, aerr)
	}
	requireContent(t, root, map[string]string{"-a.txt": "v1\n", "a.txt": "decoy changed\n"})
}

// TestRestoreCopiedActionRunsInZshForAnEqualsLedName pastes the printed command into
// zsh itself, whose default EQUALS option would turn a bare "=true" into the path of
// the true command. The quoted operand must reach awa literally and restore the file.
func TestRestoreCopiedActionRunsInZshForAnEqualsLedName(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("zsh word expansion is a Unix shell concern")
	}
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("zsh is not installed")
	}
	root := initProject(t)
	writeAt(t, root, "=true", "v1\n")
	id := checkpointID(t, root)
	writeAt(t, root, "=true", "v2\n")

	code, preview, stderr := awa(t, root, "restore", id, "--", "=true")
	if code != 0 {
		t.Fatalf("preview exit = %d, stderr = %q", code, stderr)
	}
	apply := emittedCommand(t, preview, "apply")
	if want := "awa restore --apply " + id + " -- '=true'"; apply != want {
		t.Fatalf("apply = %q, want %q", apply, want)
	}
	cmd := exec.Command(zsh, "-f", "-c", apply) //nolint:gosec // the printed command under test
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PATH="+filepath.Dir(awaBinary())+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the copied command failed in zsh: %v\n%s", err, out)
	}
	requireContent(t, root, map[string]string{"=true": "v1\n"})
}
