//go:build windows

package fsx

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestStatNoFollowAtRefusesALinkAboveTheParent covers the Windows fallback's joined-path
// stat, which on its own checks only the parent's final component. A directory link two
// levels above the leaf must still be named as a link — whether the leaf is missing in
// the target (otherwise read as absent) or present there (otherwise read as a real node)
// — exactly as the descriptor-relative platforms answer. The control proves a plain
// missing path is still absent.
func TestStatNoFollowAtRefusesALinkAboveTheParent(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outside, "present"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "present", "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "sub")); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	for _, rel := range []string{"sub/deep/g.txt", "sub/present/f.txt", "sub/f.txt"} {
		err := Native.StatNoFollowAt(root, rel)
		if !IsSymlinkOpenRejection(err) {
			t.Errorf("StatNoFollowAt(%s) = %v, want a symlink rejection", rel, err)
		}
	}
	if err := Native.StatNoFollowAt(root, "real/deep/g.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("StatNoFollowAt(real/deep/g.txt) = %v, want absent", err)
	}
}

// TestReplaceRefusedByModeMatchesTheReadOnlyAttribute ties the predicate to what the
// platform reports: Go maps the read-only attribute to 0444, and a rename onto such a
// file is refused while one onto a writable file succeeds.
func TestReplaceRefusedByModeMatchesTheReadOnlyAttribute(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name     string
		readOnly bool
	}{{"writable", false}, {"read-only", true}} {
		p := filepath.Join(dir, tc.name)
		if err := os.WriteFile(p, []byte("old"), 0o644); err != nil {
			t.Fatal(err)
		}
		if tc.readOnly {
			if err := os.Chmod(p, 0o444); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(p, 0o644) })
		}
		info, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := Native.ReplaceRefusedByMode(info.Mode().Perm()); got != tc.readOnly {
			t.Errorf("%s: ReplaceRefusedByMode(%v) = %v, want %v", tc.name, info.Mode().Perm(), got, tc.readOnly)
		}
		tmp := p + ".new"
		if err := os.WriteFile(tmp, []byte("new"), 0o644); err != nil {
			t.Fatal(err)
		}
		renameErr := os.Rename(tmp, p)
		if tc.readOnly != (renameErr != nil) {
			t.Errorf("%s: rename onto it = %v; the predicate does not match the platform", tc.name, renameErr)
		}
	}
}
