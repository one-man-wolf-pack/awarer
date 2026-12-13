//go:build darwin || linux || freebsd

package acceptance

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A Unix filename may legally contain a backslash. Before I-052 such a name made
// checkpoint fail and every scan report it as a read error, because the worktree
// reopen applied the store's path grammar. These scenarios drive the built binary
// through capture, comparison, restore and run evidence with each backslash name kept
// beside the slash-separated path it resembles, so every assertion can tell which one
// an operation reached.

const (
	bsLeaf      = `back\slash.txt`
	slashLeaf   = "back/slash.txt"
	bsNested    = `d\e/f`
	slashNested = "d/e/f"
)

// bsDisk is rel's native path, splitting on "/" only so a backslash stays in its name.
func bsDisk(root, rel string) string {
	return filepath.Join(append([]string{root}, strings.Split(rel, "/")...)...)
}

func bsWrite(t *testing.T, root, rel, content string) {
	t.Helper()
	p := bsDisk(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func bsRead(t *testing.T, root, rel string) string {
	t.Helper()
	b, err := os.ReadFile(bsDisk(root, rel)) //nolint:gosec // test fixture path
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(b)
}

type bsChangesDoc struct {
	Data struct {
		Changes []struct {
			Status  string `json:"status"`
			OldPath string `json:"old_path"`
			NewPath string `json:"new_path"`
			Note    string `json:"note"`
		} `json:"changes"`
		Summary struct {
			Modified int `json:"modified"`
			Skipped  int `json:"skipped"`
		} `json:"summary"`
		Scope struct {
			SkippedInScope int `json:"skipped_in_scope"`
		} `json:"scope"`
	} `json:"data"`
}

func bsChanges(t *testing.T, root string, args ...string) bsChangesDoc {
	t.Helper()
	code, stdout, stderr := awa(t, root, append([]string{"changes", "--json"}, args...)...)
	if code != 0 {
		t.Fatalf("changes %v exit = %d, stderr = %q", args, code, stderr)
	}
	return decodeJSON[bsChangesDoc](t, "changes", stdout)
}

func (d bsChangesDoc) paths() []string {
	var out []string
	for _, c := range d.Data.Changes {
		out = append(out, c.Status+" "+c.NewPath)
	}
	slices.Sort(out)
	return out
}

func newBackslashProject(t *testing.T) (root, id string) {
	t.Helper()
	root = initProject(t)
	bsWrite(t, root, bsLeaf, "backslash leaf v1\n")
	bsWrite(t, root, slashLeaf, "slash leaf\n")
	bsWrite(t, root, bsNested, "backslash ancestor v1\n")
	bsWrite(t, root, slashNested, "slash ancestor\n")
	bsWrite(t, root, "plain.txt", "ordinary\n")
	return root, checkpointID(t, root)
}

func TestBackslashNamesAreCheckpointedComparedAndDiffed(t *testing.T) {
	root, id := newBackslashProject(t)

	if got := bsChanges(t, root, id+"..now").paths(); len(got) != 0 {
		t.Fatalf("an unchanged worktree compares as %v, want no changes", got)
	}

	bsWrite(t, root, bsLeaf, "backslash leaf v2\n")
	bsWrite(t, root, bsNested, "backslash ancestor v2\n")
	doc := bsChanges(t, root, id+"..now")
	want := []string{"modified " + bsLeaf, "modified " + bsNested}
	if got := doc.paths(); !slices.Equal(got, want) {
		t.Fatalf("changes = %v, want exactly %v (the slash-separated counterparts are unchanged)", got, want)
	}
	for _, c := range doc.Data.Changes {
		if c.OldPath != c.NewPath || c.Note != "" {
			t.Errorf("change %+v: want an exact in-place modification with no note", c)
		}
	}
	if doc.Data.Summary.Modified != 2 || doc.Data.Summary.Skipped != 0 || doc.Data.Scope.SkippedInScope != 0 {
		t.Errorf("summary %+v scope %+v: want 2 modified and nothing skipped", doc.Data.Summary, doc.Data.Scope)
	}

	// A filter naming the exact spelling selects that path only, and the slash spelling
	// selects nothing that changed.
	if got := bsChanges(t, root, id+"..now", "--", bsLeaf).paths(); !slices.Equal(got, []string{"modified " + bsLeaf}) {
		t.Errorf("changes -- %s = %v", bsLeaf, got)
	}
	if got := bsChanges(t, root, id+"..now", "--", slashLeaf).paths(); len(got) != 0 {
		t.Errorf("changes -- %s = %v, want nothing: the slash path did not change", slashLeaf, got)
	}

	// The checkpoint retained the backslash file's bytes.
	code, diff, stderr := awa(t, root, "diff", id+"..now", "--", bsNested)
	if code != 0 {
		t.Fatalf("diff exit = %d, stderr = %q", code, stderr)
	}
	for _, line := range []string{"-backslash ancestor v1", "+backslash ancestor v2"} {
		if !strings.Contains(diff, line) {
			t.Errorf("diff -- %s lacks %q:\n%s", bsNested, line, diff)
		}
	}
	for _, line := range strings.Split(diff, "\n") {
		if line == "-slash ancestor" || line == "+slash ancestor" {
			t.Errorf("diff read the slash counterpart:\n%s", diff)
		}
	}
}

func TestBackslashNamesRestoreExactlyAndUndo(t *testing.T) {
	root, id := newBackslashProject(t)
	bsWrite(t, root, bsLeaf, "backslash leaf v2\n")
	bsWrite(t, root, bsNested, "backslash ancestor v2\n")

	before := snapshot(t, root)
	code, preview := restoreJSON(t, root, id, "--", bsLeaf)
	if code != 0 || preview.Data.Counts.Replace != 1 || !slices.Equal(preview.Data.Selection.Paths, []string{bsLeaf}) {
		t.Fatalf("preview exit %d counts %+v selection %v", code, preview.Data.Counts, preview.Data.Selection.Paths)
	}
	if after := snapshot(t, root); after != before {
		t.Fatalf("preview mutated the worktree:\nbefore:\n%s\nafter:\n%s", before, after)
	}

	code, applied := restoreJSON(t, root, "--apply", id, "--", bsLeaf)
	if code != 0 || applied.Data.Outcome != "applied" || applied.Data.Recovery == nil {
		t.Fatalf("apply exit %d outcome %q recovery %v failures %+v", code, applied.Data.Outcome, applied.Data.Recovery, applied.Data.Failures)
	}
	for rel, want := range map[string]string{
		bsLeaf:      "backslash leaf v1\n",
		slashLeaf:   "slash leaf\n",
		bsNested:    "backslash ancestor v2\n",
		slashNested: "slash ancestor\n",
	} {
		if got := bsRead(t, root, rel); got != want {
			t.Errorf("after restoring %s, %s = %q, want %q", bsLeaf, rel, got, want)
		}
	}

	// The recovery observation captured the backslash file's prior bytes.
	code, undone := restoreJSON(t, root, "--apply", applied.Data.Recovery.Ref, "--", bsLeaf)
	if code != 0 || undone.Data.Outcome != "applied" {
		t.Fatalf("undo exit %d outcome %q failures %+v", code, undone.Data.Outcome, undone.Data.Failures)
	}
	if got := bsRead(t, root, bsLeaf); got != "backslash leaf v2\n" {
		t.Errorf("undo left %s = %q, want the pre-restore bytes", bsLeaf, got)
	}

	// Under a backslash ancestor, and creating it again after deletion.
	if err := os.RemoveAll(bsDisk(root, `d\e`)); err != nil {
		t.Fatal(err)
	}
	code, created := restoreJSON(t, root, "--apply", id, "--", bsNested)
	if code != 0 || created.Data.Outcome != "applied" || created.Data.Counts.Create != 1 {
		t.Fatalf("recreate exit %d outcome %q counts %+v failures %+v", code, created.Data.Outcome, created.Data.Counts, created.Data.Failures)
	}
	if got := bsRead(t, root, bsNested); got != "backslash ancestor v1\n" {
		t.Errorf("%s = %q, want the checkpointed bytes", bsNested, got)
	}
	if got := bsRead(t, root, slashNested); got != "slash ancestor\n" {
		t.Errorf("%s = %q, want it untouched", slashNested, got)
	}
}

type bsRunDoc struct {
	Data struct {
		Cache struct {
			Status    string `json:"status"`
			Diagnosis struct {
				Nearest struct {
					Reason       string `json:"reason"`
					ChangedPaths struct {
						Items []struct {
							Path   string `json:"path"`
							Status string `json:"status"`
						} `json:"items"`
					} `json:"changed_paths"`
				} `json:"nearest"`
			} `json:"diagnosis"`
		} `json:"cache"`
		Inputs struct {
			SkippedCount int `json:"skipped_count"`
		} `json:"inputs"`
	} `json:"data"`
}

func bsRun(t *testing.T, root string) bsRunDoc {
	t.Helper()
	code, stdout, stderr := awa(t, root, "run", "--json", "--stdin", "null", "--", "cat", bsLeaf)
	if code != 0 {
		t.Fatalf("run exit = %d, stderr = %q", code, stderr)
	}
	return decodeJSON[bsRunDoc](t, "run", stdout)
}

// TestBackslashNameIsAKeyedRunInput proves the backslash file is read into the run's
// input identity rather than skipped: an unchanged worktree reuses the result, and
// changing only that file is a miss naming its exact path.
func TestBackslashNameIsAKeyedRunInput(t *testing.T) {
	root, _ := newBackslashProject(t)

	first := bsRun(t, root)
	if first.Data.Cache.Status != "miss" || first.Data.Inputs.SkippedCount != 0 {
		t.Fatalf("first run cache %q skipped %d: want a stored miss with no skipped inputs", first.Data.Cache.Status, first.Data.Inputs.SkippedCount)
	}
	if again := bsRun(t, root); again.Data.Cache.Status != "hit" {
		t.Fatalf("repeat over unchanged inputs cache = %q, want hit", again.Data.Cache.Status)
	}

	bsWrite(t, root, bsLeaf, "backslash leaf v2\n")
	changed := bsRun(t, root)
	if changed.Data.Cache.Status != "miss" {
		t.Fatalf("after changing %s cache = %q, want miss", bsLeaf, changed.Data.Cache.Status)
	}
	near := changed.Data.Cache.Diagnosis.Nearest
	if near.Reason != "input-tree-differs" || len(near.ChangedPaths.Items) != 1 || near.ChangedPaths.Items[0].Path != bsLeaf {
		t.Errorf("miss diagnosis %+v: want input-tree-differs naming exactly %s", near, bsLeaf)
	}
	if again := bsRun(t, root); again.Data.Cache.Status != "hit" {
		t.Errorf("repeat after the change cache = %q, want hit", again.Data.Cache.Status)
	}
}
