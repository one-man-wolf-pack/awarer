package acceptance

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestAcceptanceRenameKeepsModeChange covers a rename plus a permission change on the
// built binary: changes and diff, human and JSON, disclose both recorded modes with the
// rename, and an unchanged-mode rename discloses none.
func TestAcceptanceRenameKeepsModeChange(t *testing.T) {
	root := initProject(t)
	write(t, root, "run.sh", "#!/bin/sh\necho renamed\n")
	write(t, root, "keep.txt", "kept as is\n")
	if err := os.Chmod(filepath.Join(root, "run.sh"), 0o644); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	if code, _, stderr := awa(t, root, "checkpoint"); code != 0 {
		t.Fatalf("checkpoint exit=%d stderr=%q", code, stderr)
	}
	// Windows has no executable bit; its one permission is the read-only attribute,
	// which Go reports as 0444 against 0666.
	newMode, oldTok, newTok := os.FileMode(0o755), "0644", "0755"
	if runtime.GOOS == "windows" {
		newMode, oldTok, newTok = 0o444, "0666", "0444"
	}
	moved := filepath.Join(root, "run2.sh")
	if err := os.Rename(filepath.Join(root, "run.sh"), moved); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if err := os.Chmod(moved, newMode); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(moved, 0o644) })
	if err := os.Rename(filepath.Join(root, "keep.txt"), filepath.Join(root, "kept.txt")); err != nil {
		t.Fatalf("rename: %v", err)
	}
	wantMode := "mode " + oldTok + " -> " + newTok

	code, stdout, _ := awa(t, root, "changes")
	if code != 0 || !strings.Contains(stdout, "R run.sh -> run2.sh ("+wantMode+")") ||
		!strings.Contains(stdout, "R keep.txt -> kept.txt\n") {
		t.Fatalf("changes: exit=%d\n%s", code, stdout)
	}
	code, stdout, _ = awa(t, root, "diff")
	if code != 0 || !strings.Contains(stdout, "R run2.sh (renamed (content unchanged), "+wantMode+")") ||
		!strings.Contains(stdout, "R kept.txt (renamed (content unchanged))\n") {
		t.Fatalf("diff: exit=%d\n%s", code, stdout)
	}

	for _, cmd := range []string{"changes", "diff"} {
		code, stdout, stderr := awa(t, root, cmd, "--json")
		if code != 0 {
			t.Fatalf("%s --json exit=%d stderr=%q", cmd, code, stderr)
		}
		var env struct {
			Data struct {
				Changes []map[string]any `json:"changes"`
				Files   []map[string]any `json:"files"`
				Summary map[string]int   `json:"summary"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(stdout), &env); err != nil {
			t.Fatalf("%s: invalid JSON: %v", cmd, err)
		}
		if env.Data.Summary["renamed"] != 2 || env.Data.Summary["added"] != 0 || env.Data.Summary["deleted"] != 0 {
			t.Fatalf("%s: summary %v, want two renames", cmd, env.Data.Summary)
		}
		for _, c := range append(env.Data.Changes, env.Data.Files...) {
			switch c["new_path"] {
			case "run2.sh":
				if c["old_mode"] != oldTok || c["new_mode"] != newTok || c["content_diff_available"] != false {
					t.Errorf("%s: rename+mode element %v", cmd, c)
				}
			case "kept.txt":
				if c["old_mode"] != c["new_mode"] || c["old_mode"] == nil {
					t.Errorf("%s: unchanged-mode rename element %v", cmd, c)
				}
			}
		}
	}
}

// corruptLargestBlobTail flips one byte near the end of the largest stored blob,
// past the binary classification prefix, keeping its length.
func corruptLargestBlobTail(t *testing.T, root string) {
	t.Helper()
	var target string
	var size int64
	err := filepath.WalkDir(filepath.Join(root, ".awa", "store", "blobs"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Size() > size {
			target, size = p, info.Size()
		}
		return nil
	})
	if err != nil || target == "" {
		t.Fatalf("finding the largest blob: %v", err)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read blob: %v", err)
	}
	data[len(data)-2] ^= 0x5a
	if err := os.Chmod(target, 0o644); err != nil {
		t.Fatalf("chmod blob: %v", err)
	}
	if err := os.WriteFile(target, data, 0o644); err != nil {
		t.Fatalf("write blob: %v", err)
	}
}

// TestAcceptanceLargeBinaryDiffStillVerifiesStoredBytes covers the bounded binary
// path on the built binary: a large binary change reports binary content, and the
// same diff over a stored blob corrupted after its classification prefix fails as
// storage corruption rather than reporting binary content.
func TestAcceptanceLargeBinaryDiffStillVerifiesStoredBytes(t *testing.T) {
	root := initProject(t)
	payload := bytes.Repeat([]byte{0x7f, 0, 0xfe, 0x01}, (6<<20)/4)
	if err := os.WriteFile(filepath.Join(root, "asset.bin"), payload, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if code, _, stderr := awa(t, root, "checkpoint"); code != 0 {
		t.Fatalf("checkpoint exit=%d stderr=%q", code, stderr)
	}
	payload[0] = 0x55
	if err := os.WriteFile(filepath.Join(root, "asset.bin"), payload, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	code, stdout, stderr := awa(t, root, "diff")
	if code != 0 || !strings.Contains(stdout, "M asset.bin (binary content changed)") {
		t.Fatalf("diff of a large binary: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	corruptLargestBlobTail(t, root)
	code, stdout, stderr = awa(t, root, "diff")
	if code != 5 || strings.Contains(stdout, "binary content changed") || !strings.Contains(stderr, "corrupt") {
		t.Fatalf("diff over a tail-corrupted blob: exit=%d stdout=%q stderr=%q, want storage corruption", code, stdout, stderr)
	}
	// A streamed JSON document that fails mid-stream is left unterminated and framed as
	// partial output; it never reads as a completed document.
	code, stdout, stderr = awa(t, root, "diff", "--json")
	if code != 5 || json.Valid([]byte(stdout)) || strings.Contains(stdout, "binary") || !strings.Contains(stderr, "partial output") {
		t.Fatalf("diff --json over a tail-corrupted blob: exit=%d stdout=%q stderr=%q, want an unterminated partial document", code, stdout, stderr)
	}
}
