package acceptance

import (
	"bytes"
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

// indexRecoveryNotice is the substring of the warning a writer prints after it
// discarded a corrupt worktree index.
const indexRecoveryNotice = "worktree index was corrupt"

var indexFiles = []string{"worktree.sqlite", "worktree.sqlite-wal", "worktree.sqlite-shm"}

func indexDir(root string) string { return filepath.Join(root, ".awa", "indexes") }

// corruptIndex replaces only the derived index with non-database bytes, leaving every
// record, blob and configuration file alone.
func corruptIndex(t *testing.T, root string) []byte {
	t.Helper()
	garbage := bytes.Repeat([]byte("this is not a sqlite page "), 300)
	for _, name := range indexFiles {
		_ = os.Remove(filepath.Join(indexDir(root), name))
	}
	if err := os.WriteFile(filepath.Join(indexDir(root), indexFiles[0]), garbage, 0o600); err != nil {
		t.Fatal(err)
	}
	return garbage
}

func readIndex(t *testing.T, root string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(indexDir(root), indexFiles[0]))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// snapshotEvidence reads every regular file under the retained evidence and
// configuration locations, so later assertions prove they were neither rewritten nor
// removed. New files (a new checkpoint or run) are allowed; existing bytes are not.
func snapshotEvidence(t *testing.T, root string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	for _, rel := range []string{".awa/checkpoints", ".awa/runs", ".awa/store/blobs"} {
		base := filepath.Join(root, filepath.FromSlash(rel))
		err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.Type().IsRegular() {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			out[p] = b
			return nil
		})
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	for _, rel := range []string{"awa.toml", ".awa/config.toml"} {
		if b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))); err == nil {
			out[rel] = b
		}
	}
	return out
}

func assertEvidenceKept(t *testing.T, root string, before map[string][]byte) {
	t.Helper()
	for p, b := range before {
		var got []byte
		var err error
		if filepath.IsAbs(p) {
			got, err = os.ReadFile(p)
		} else {
			got, err = os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
		}
		if err != nil {
			t.Fatalf("retained file gone: %s: %v", p, err)
		}
		if !bytes.Equal(got, b) {
			t.Fatalf("retained file rewritten: %s", p)
		}
	}
}

func countLines(t *testing.T, path string) int {
	t.Helper()
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(b), "\n")
}

// TestCorruptIndexRecoveredByCheckpointAndRun replaces only the index with garbage
// after real evidence exists, and shows checkpoint and run (cached and --no-cache)
// rebuild it without an operator reset: each prints the notice, observes the actual
// worktree, executes the child exactly once, and leaves retained evidence and
// configuration byte-for-byte.
func TestCorruptIndexRecoveredByCheckpointAndRun(t *testing.T) {
	root := initProject(t)
	h := helper(t)
	counter := filepath.Join(t.TempDir(), "runs.txt")
	write(t, root, "data.txt", "v1")
	if code, _, stderr := awa(t, root, "checkpoint", "-m", "first"); code != 0 {
		t.Fatalf("seed checkpoint: exit %d: %s", code, stderr)
	}
	if code, _, stderr := awa(t, root, "run", "--", h, "-out", "seed"); code != 0 {
		t.Fatalf("seed run: exit %d: %s", code, stderr)
	}
	before := snapshotEvidence(t, root)
	firstIDs := checkpointIDs(t, root)

	// Checkpoint: the worktree changed while the index was unusable; the new
	// checkpoint must record what is on disk now.
	corruptIndex(t, root)
	write(t, root, "data.txt", "v2")
	code, _, stderr := awa(t, root, "checkpoint", "-m", "after corruption")
	if code != 0 || !strings.Contains(stderr, indexRecoveryNotice) {
		t.Fatalf("checkpoint over a corrupt index: exit %d, stderr %q", code, stderr)
	}
	if strings.Count(stderr, indexRecoveryNotice) != 1 {
		t.Fatalf("recovery notice printed %d times: %q", strings.Count(stderr, indexRecoveryNotice), stderr)
	}
	if ids := checkpointIDs(t, root); len(ids) != len(firstIDs)+1 {
		t.Fatalf("checkpoints = %d, want %d", len(ids), len(firstIDs)+1)
	}
	if code, stdout, _ := awa(t, root, "changes"); code != 0 || !strings.Contains(stdout, "no changes") {
		t.Fatalf("latest checkpoint does not match the worktree: exit %d, %q", code, stdout)
	}
	if code, stdout, stderr := awa(t, root, "doctor"); code != 0 {
		t.Fatalf("doctor after recovery: exit %d\n%s\n%s", code, stdout, stderr)
	}
	assertEvidenceKept(t, root, before)

	// Run: one execution, recovered before the child, output delivered.
	corruptIndex(t, root)
	code, stdout, stderr := awa(t, root, "run", "--", h, "-out", "after", "-append", counter)
	if code != 0 || stdout != "after" || !strings.Contains(stderr, indexRecoveryNotice) {
		t.Fatalf("run over a corrupt index: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if n := countLines(t, counter); n != 1 {
		t.Fatalf("child executed %d times, want 1", n)
	}

	// The no-cache path takes the same lock and recovers the same way.
	corruptIndex(t, root)
	code, stdout, stderr = awa(t, root, "run", "--no-cache", "--", h, "-out", "uncached", "-append", counter)
	if code != 0 || stdout != "uncached" || !strings.Contains(stderr, indexRecoveryNotice) {
		t.Fatalf("--no-cache run over a corrupt index: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if n := countLines(t, counter); n != 2 {
		t.Fatalf("child executed %d times in total, want 2", n)
	}
	assertEvidenceKept(t, root, before)

	// The seed run stays reusable after all of it: back on its inputs, it replays.
	write(t, root, "data.txt", "v1")
	if code, _, stderr := awa(t, root, "run", "--", h, "-out", "seed"); code != 0 || !isHit(stderr) {
		t.Fatalf("seed run no longer replays: exit %d, stderr %q", code, stderr)
	}
}

// TestCorruptIndexNotRepairedByReaders shows read-only commands neither repair nor
// remove a corrupt index: diagnosis and accelerated comparison leave its bytes alone.
func TestCorruptIndexNotRepairedByReaders(t *testing.T) {
	root := initProject(t)
	write(t, root, "data.txt", "v1")
	if code, _, stderr := awa(t, root, "checkpoint"); code != 0 {
		t.Fatalf("seed checkpoint: exit %d: %s", code, stderr)
	}
	garbage := corruptIndex(t, root)
	for _, args := range [][]string{{"changes"}, {"status"}, {"doctor"}} {
		code, _, stderr := awa(t, root, args...)
		if strings.Contains(stderr, indexRecoveryNotice) {
			t.Fatalf("%v reported a rebuild: %q", args, stderr)
		}
		if args[0] == "changes" && code != 0 {
			t.Fatalf("changes over a corrupt index: exit %d: %s", code, stderr)
		}
		if !bytes.Equal(readIndex(t, root), garbage) {
			t.Fatalf("%v changed the corrupt index", args)
		}
	}
}

// TestNewerIndexNotRecovered: an index stamped by a newer awa is refused with the
// state-action exit and left as it was; it is not a corruption verdict.
func TestNewerIndexNotRecovered(t *testing.T) {
	root := initProject(t)
	write(t, root, "data.txt", "v1")
	if code, _, stderr := awa(t, root, "checkpoint"); code != 0 {
		t.Fatalf("seed checkpoint: exit %d: %s", code, stderr)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(indexDir(root), indexFiles[0]))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE newer_feature (x INTEGER); UPDATE schema_meta SET version = 999; PRAGMA wal_checkpoint(TRUNCATE);"); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	newer := readIndex(t, root)

	for _, args := range [][]string{{"checkpoint"}, {"run", "--", helper(t), "-out", "x"}} {
		code, _, stderr := awa(t, root, args...)
		if code != 5 || strings.Contains(stderr, indexRecoveryNotice) || !strings.Contains(stderr, "newer") {
			t.Fatalf("%v over a newer index: exit %d, stderr %q", args[0], code, stderr)
		}
		if !bytes.Equal(readIndex(t, root), newer) {
			t.Fatalf("%v changed a newer awa's index", args[0])
		}
	}
}
