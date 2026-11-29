package cli

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var bContentHash = regexp.MustCompile(`"path":"b\.go","kind":"file","content_hash":"blake3:([0-9a-f]{64})"`)

// substituteLatestDigest flips one hex digit of b.go's digest in the checkpoint that
// holds it, leaving the line count and the header untouched.
func substituteLatestDigest(t *testing.T, root string) {
	t.Helper()
	manifests, err := filepath.Glob(filepath.Join(root, ".awa", "checkpoints", "*", "manifest.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range manifests {
		data, err := os.ReadFile(m)
		if err != nil {
			t.Fatal(err)
		}
		loc := bContentHash.FindSubmatchIndex(data)
		if loc == nil {
			continue
		}
		last := loc[3] - 1
		if data[last] == '0' {
			data[last] = '1'
		} else {
			data[last] = '0'
		}
		if err := os.Remove(m); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(m, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Fatal("fixture: no checkpoint manifest holds b.go")
}

func countBlobs(t *testing.T, root string) int {
	t.Helper()
	n := 0
	err := filepath.WalkDir(filepath.Join(root, ".awa", "store", "blobs"), func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			n++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func decodeGC(t *testing.T, stdout string) gcView {
	t.Helper()
	var env struct {
		Data gcView `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("invalid gc JSON: %v\n%s", err, stdout)
	}
	return env.Data
}

func TestGcSubstitutedManifestHashBlocksDryRunAndApply(t *testing.T) {
	root := initProject(t)
	checkpointFile(t, root, "a.go", "package a")
	if err := os.Remove(filepath.Join(root, "a.go")); err != nil {
		t.Fatal(err)
	}
	checkpointFile(t, root, "b.go", "package b")

	// Healthy precondition: keep-last 0 expires the first checkpoint, so the preview has
	// a dependent blob sweep for the corruption to suppress.
	code, healthy, stderr := run("gc", "--root", root, "--keep-last", "0", "--dry-run", "--json")
	if code != int(ExitSuccess) {
		t.Fatalf("fixture: healthy preview exit = %d, stderr=%q", code, stderr)
	}
	if !hasGCCandidate(decodeGC(t, healthy), "blob", "delete", "") {
		t.Fatalf("fixture: healthy preview plans no blob deletion:\n%s", healthy)
	}

	substituteLatestDigest(t, root)
	blobsBefore := countBlobs(t, root)

	for _, args := range [][]string{
		{"gc", "--root", root, "--keep-last", "0", "--dry-run", "--json"},
		{"gc", "--root", root, "--keep-last", "0", "--json"},
	} {
		code, stdout, stderr := run(args...)
		if code != int(ExitStateActionRequired) {
			t.Fatalf("%v exit = %d, want %d; stderr=%q", args[3:], code, ExitStateActionRequired, stderr)
		}
		data := decodeGC(t, stdout)
		if !hasGCCandidate(data, "checkpoint", "blocked", "checkpoint-corrupt") {
			t.Errorf("%v: no blocked checkpoint-corrupt candidate:\n%s", args[3:], stdout)
		}
		if hasGCCandidate(data, "blob", "delete", "") {
			t.Errorf("%v: blob deletion advertised from unverified reachability:\n%s", args[3:], stdout)
		}
		if data.Summary.Deleted != 0 {
			t.Errorf("%v: deleted %d", args[3:], data.Summary.Deleted)
		}
	}
	if after := countBlobs(t, root); after != blobsBefore {
		t.Fatalf("blob count %d -> %d under a corrupt retained manifest", blobsBefore, after)
	}

	code, stdout, _ := run("doctor", "--root", root, "--json")
	if code != int(ExitStateActionRequired) {
		t.Fatalf("doctor exit = %d, want %d", code, ExitStateActionRequired)
	}
	if !strings.Contains(stdout, `"checkpoint-manifest-corrupt"`) || strings.Contains(stdout, `"checkpoint-missing-blob"`) {
		t.Fatalf("doctor must report manifest corruption, not a missing blob:\n%s", stdout)
	}
}

func hasGCCandidate(v gcView, kind, action, reason string) bool {
	for _, c := range v.Candidates {
		if c.Kind == kind && c.Action == action && (reason == "" || c.Reason == reason) {
			return true
		}
	}
	return false
}
