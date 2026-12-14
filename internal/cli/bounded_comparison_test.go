package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

type comparisonChange struct {
	Status               string `json:"status"`
	OldPath              string `json:"old_path"`
	NewPath              string `json:"new_path"`
	OldMode              string `json:"old_mode"`
	NewMode              string `json:"new_mode"`
	ContentDiffAvailable bool   `json:"content_diff_available"`
	Availability         string `json:"availability"`
}

type comparisonSummary struct {
	Added       int `json:"added"`
	Modified    int `json:"modified"`
	Deleted     int `json:"deleted"`
	Renamed     int `json:"renamed"`
	TypeChanged int `json:"type_changed"`
	Skipped     int `json:"skipped"`
}

// comparisonJSON runs changes or diff with --json and decodes its elements and summary.
func comparisonJSON(t *testing.T, args ...string) ([]comparisonChange, comparisonSummary) {
	t.Helper()
	code, stdout, stderr := run(append(args, "--json")...)
	if code != int(ExitSuccess) {
		t.Fatalf("%v --json exit = %d, stderr = %q", args, code, stderr)
	}
	var env struct {
		Data struct {
			Changes []comparisonChange `json:"changes"`
			Files   []comparisonChange `json:"files"`
			Summary comparisonSummary  `json:"summary"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout)
	}
	return append(env.Data.Changes, env.Data.Files...), env.Data.Summary
}

func findChange(t *testing.T, changes []comparisonChange, status, newPath string) comparisonChange {
	t.Helper()
	for _, c := range changes {
		if c.Status == status && (c.NewPath == newPath || (status == "deleted" && c.OldPath == newPath)) {
			return c
		}
	}
	t.Fatalf("no %s change for %s in %+v", status, newPath, changes)
	return comparisonChange{}
}

func moveFile(t *testing.T, root, from, to string, mode os.FileMode) {
	t.Helper()
	dst := filepath.Join(root, filepath.FromSlash(to))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Rename(filepath.Join(root, filepath.FromSlash(from)), dst); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if err := os.Chmod(dst, mode); err != nil {
		t.Fatalf("chmod: %v", err)
	}
}

// TestRenameModeChangeInChangesAndDiff proves a recorded permission change survives
// rename pairing in the built changes and diff, human and JSON, while an
// unchanged-mode rename shows no mode change, pairing and counts are unchanged, and
// the no-renames control reports the same modes on its delete and add.
func TestRenameModeChangeInChangesAndDiff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no executable bit, so chmod cannot produce a mode change there")
	}
	root := initProject(t)
	writeFile(t, root, "run.sh", "#!/bin/sh\necho run\n")
	writeFile(t, root, "keep.txt", "kept content\n")
	if code, _, stderr := run("checkpoint", "--root", root); code != int(ExitSuccess) {
		t.Fatalf("checkpoint exit = %d, stderr = %q", code, stderr)
	}
	moveFile(t, root, "run.sh", "bin/run.sh", 0o755)
	moveFile(t, root, "keep.txt", "kept.txt", 0o644)

	code, stdout, stderr := run("changes", "--root", root)
	if code != int(ExitSuccess) {
		t.Fatalf("changes exit = %d, stderr = %q", code, stderr)
	}
	if !strings.Contains(stdout, "R run.sh -> bin/run.sh (mode 0644 -> 0755)") {
		t.Errorf("changes stdout = %q, want the rename with its mode change", stdout)
	}
	if !strings.Contains(stdout, "R keep.txt -> kept.txt\n") {
		t.Errorf("changes stdout = %q, want the unchanged-mode rename without annotation", stdout)
	}

	for _, cmd := range []string{"changes", "diff"} {
		changes, sum := comparisonJSON(t, cmd, "--root", root)
		// The new bin/ directory is its own added entry; only the files pair.
		if sum != (comparisonSummary{Added: 1, Renamed: 2}) || len(changes) != 3 {
			t.Fatalf("%s: summary %+v over %+v, want two renames and the new directory", cmd, sum, changes)
		}
		chmod := findChange(t, changes, "renamed", "bin/run.sh")
		if chmod.OldPath != "run.sh" || chmod.OldMode != "0644" || chmod.NewMode != "0755" || chmod.ContentDiffAvailable {
			t.Errorf("%s: rename+chmod = %+v, want 0644 -> 0755 metadata-only", cmd, chmod)
		}
		same := findChange(t, changes, "renamed", "kept.txt")
		if same.OldMode != "0644" || same.NewMode != "0644" {
			t.Errorf("%s: unchanged-mode rename = %+v, want 0644 on both sides", cmd, same)
		}
		if cmd == "diff" && (chmod.Availability != "metadata" || same.Availability != "metadata") {
			t.Errorf("diff: renames must stay metadata-only, got %q / %q", chmod.Availability, same.Availability)
		}
	}

	code, stdout, stderr = run("diff", "--root", root)
	if code != int(ExitSuccess) {
		t.Fatalf("diff exit = %d, stderr = %q", code, stderr)
	}
	if !strings.Contains(stdout, "R bin/run.sh (renamed (content unchanged), mode 0644 -> 0755)") {
		t.Errorf("diff stdout = %q, want the rename with its mode change", stdout)
	}
	if !strings.Contains(stdout, "R kept.txt (renamed (content unchanged))\n") {
		t.Errorf("diff stdout = %q, want the unchanged-mode rename without a mode", stdout)
	}
	if strings.Contains(stdout, "@@") {
		t.Errorf("diff stdout = %q: a content-unchanged rename must not invent a hunk", stdout)
	}

	changes, sum := comparisonJSON(t, "changes", "--root", root, "--no-renames")
	if sum != (comparisonSummary{Added: 3, Deleted: 2}) {
		t.Fatalf("no-renames summary = %+v", sum)
	}
	if d := findChange(t, changes, "deleted", "run.sh"); d.OldMode != "0644" || d.NewMode != "" {
		t.Errorf("no-renames delete = %+v", d)
	}
	if a := findChange(t, changes, "added", "bin/run.sh"); a.NewMode != "0755" || a.OldMode != "" {
		t.Errorf("no-renames add = %+v", a)
	}
}

type statusDirty struct {
	Computed bool              `json:"computed"`
	Dirty    bool              `json:"dirty"`
	Summary  comparisonSummary `json:"summary"`
}

type statusReview struct {
	Dirty    statusDirty `json:"dirty"`
	Partial  bool        `json:"partial"`
	Warnings []struct {
		Section string `json:"section"`
		Code    string `json:"code"`
	} `json:"warnings"`
}

func statusReviewJSON(t *testing.T, root string) statusReview {
	t.Helper()
	code, stdout, stderr := run("status", "--json", "--root", root)
	if code != int(ExitSuccess) {
		t.Fatalf("status --json exit = %d, stderr = %q", code, stderr)
	}
	var env struct {
		Data struct {
			Review statusReview `json:"review"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout)
	}
	return env.Data.Review
}

// mixedEdits changes a checkpointed project with every common status: a modify, an
// add, a delete, a rename and a type change.
func mixedEdits(t *testing.T, root string) {
	t.Helper()
	writeFile(t, root, "mod.txt", "modified\n")
	writeFile(t, root, "new.txt", "brand new\n")
	if err := os.Remove(filepath.Join(root, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	moveFile(t, root, "from.txt", "to.txt", 0o644)
	if err := os.Remove(filepath.Join(root, "kind")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "kind/inner.txt", "now a directory\n")
}

func mixedBaseline(t *testing.T) string {
	t.Helper()
	root := initProject(t)
	writeFile(t, root, "mod.txt", "original\n")
	writeFile(t, root, "gone.txt", "to be deleted\n")
	writeFile(t, root, "from.txt", "renamed content\n")
	writeFile(t, root, "kind", "a file first\n")
	if code, _, stderr := run("checkpoint", "--root", root, "-m", "baseline"); code != int(ExitSuccess) {
		t.Fatalf("checkpoint exit = %d, stderr = %q", code, stderr)
	}
	return root
}

// TestStatusAndTimelineCountsMatchCollectedChanges witnesses the stream-reduced
// summary consumers: status's dirty counts equal the changes report for the same
// latest..now comparison (status pairs no renames), and the timeline's
// checkpoint-to-checkpoint counts equal the changes report for that pair under the
// configured rename detection.
func TestStatusAndTimelineCountsMatchCollectedChanges(t *testing.T) {
	root := mixedBaseline(t)
	mixedEdits(t, root)

	rv := statusReviewJSON(t, root)
	_, plain := comparisonJSON(t, "changes", "--root", root, "--no-renames")
	if !rv.Dirty.Computed || !rv.Dirty.Dirty || rv.Dirty.Summary != plain {
		t.Fatalf("status dirty = %+v, changes --no-renames summary = %+v", rv.Dirty, plain)
	}
	if plain.Added == 0 || plain.Deleted == 0 || plain.Modified == 0 || plain.TypeChanged == 0 {
		t.Fatalf("fixture does not cover the statuses: %+v", plain)
	}

	if code, _, stderr := run("checkpoint", "--root", root, "-m", "second"); code != int(ExitSuccess) {
		t.Fatalf("checkpoint exit = %d, stderr = %q", code, stderr)
	}
	_, paired := comparisonJSON(t, "changes", "--root", root, "@-2..@-1")
	if paired.Renamed != 1 {
		t.Fatalf("pair summary %+v, want the rename paired", paired)
	}
	code, stdout, stderr := run("log", "--all", "--json", "--root", root)
	if code != int(ExitSuccess) {
		t.Fatalf("log --all --json exit = %d, stderr = %q", code, stderr)
	}
	var env struct {
		Data struct {
			Entries []struct {
				Kind     string `json:"kind"`
				Ref      string `json:"ref"`
				Added    *int   `json:"added"`
				Modified *int   `json:"modified"`
				Deleted  *int   `json:"deleted"`
				Renamed  *int   `json:"renamed"`
			} `json:"entries"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout)
	}
	found := false
	for _, e := range env.Data.Entries {
		if e.Kind != "checkpoint" || e.Ref != "@-1" {
			continue
		}
		found = true
		if e.Added == nil || *e.Added != paired.Added || *e.Modified != paired.Modified ||
			*e.Deleted != paired.Deleted || *e.Renamed != paired.Renamed {
			t.Fatalf("timeline counts %+v, changes summary %+v", e, paired)
		}
	}
	if !found {
		t.Fatalf("no @-1 checkpoint entry in %s", stdout)
	}

	code, stdout, stderr = run("log", "--root", root)
	if code != int(ExitSuccess) {
		t.Fatalf("log exit = %d, stderr = %q", code, stderr)
	}
	if !strings.Contains(stdout, "+2 ~1 -1 R1") {
		t.Errorf("log stdout = %q, want the newest checkpoint's counts", stdout)
	}
}

// TestSummaryConsumersPropagateTerminalFailure proves a comparison that fails at the
// end of its stream publishes no counts: status reports the dirty section as not
// computed with a warning, and the timeline fails rather than showing counts.
func TestSummaryConsumersPropagateTerminalFailure(t *testing.T) {
	root := mixedBaseline(t)
	mixedEdits(t, root)
	corruptCheckpointLastManifestLine(t, root)

	rv := statusReviewJSON(t, root)
	if rv.Dirty.Computed || rv.Dirty.Summary != (comparisonSummary{}) {
		t.Fatalf("status over a corrupt baseline published dirty counts: %+v", rv.Dirty)
	}
	warned := false
	for _, w := range rv.Warnings {
		if w.Section == "dirty" && w.Code == "changes-scan-failed" {
			warned = true
		}
	}
	if !rv.Partial || !warned {
		t.Fatalf("status must report the failed dirty section: partial=%v warnings=%+v", rv.Partial, rv.Warnings)
	}

	if code, _, stderr := run("checkpoint", "--root", root, "-m", "second"); code != int(ExitSuccess) {
		t.Fatalf("checkpoint exit = %d, stderr = %q", code, stderr)
	}
	code, stdout, _ := run("log", "--all", "--json", "--root", root)
	if code == int(ExitSuccess) {
		t.Fatalf("log --all over a corrupt checkpoint pair exited 0 with %s", stdout)
	}
	code, stdout, _ = run("log", "--root", root)
	if code != int(ExitSuccess) {
		t.Fatalf("log exit = %d", code)
	}
	if regexp.MustCompile(`\+\d+ ~\d+ -\d+`).MatchString(stdout) {
		t.Errorf("log stdout = %q: the corrupt pair must show no counts", stdout)
	}
}

// cancelOnFirstWrite cancels the command's root context as soon as any output is
// written, standing in for a Ctrl+C that lands after streamed output started.
type cancelOnFirstWrite struct {
	buf    bytes.Buffer
	cancel context.CancelFunc
}

func (w *cancelOnFirstWrite) Write(p []byte) (int, error) {
	w.cancel()
	return w.buf.Write(p)
}

// TestDiffJSONCancelledAfterOutputStartsIsInterrupted proves a cancellation that lands
// once diff --json has started writing, over a rename-buffered comparison, returns the
// interruption status and leaves the document unterminated rather than completing it
// as a successful diff.
func TestDiffJSONCancelledAfterOutputStartsIsInterrupted(t *testing.T) {
	root := initProject(t)
	for i := range 4 {
		writeFile(t, root, fmt.Sprintf("f%d.txt", i), fmt.Sprintf("original %d\n", i))
	}
	writeFile(t, root, "moved.txt", "moved content\n")
	if code, _, stderr := run("checkpoint", "--root", root); code != int(ExitSuccess) {
		t.Fatalf("checkpoint exit = %d, stderr = %q", code, stderr)
	}
	for i := range 4 {
		writeFile(t, root, fmt.Sprintf("f%d.txt", i), fmt.Sprintf("changed %d\n", i))
	}
	moveFile(t, root, "moved.txt", "renamed.txt", 0o644)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := &cancelOnFirstWrite{cancel: cancel}
	var errBuf bytes.Buffer
	code := Run(ctx, []string{"diff", "--json", "--root", root}, out, &errBuf)
	if code != int(ExitInterrupted) {
		t.Fatalf("exit = %d, want ExitInterrupted (%d); stdout = %q stderr = %q", code, ExitInterrupted, out.buf.String(), errBuf.String())
	}
	if out.buf.Len() == 0 || json.Valid(out.buf.Bytes()) {
		t.Fatalf("stdout = %q, want a started but unterminated document", out.buf.String())
	}
}
