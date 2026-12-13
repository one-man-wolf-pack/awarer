//go:build darwin || linux || freebsd

package fsx

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// backslashFixture lays out each backslash name beside the slash-separated path it
// could be mistaken for, with distinct bytes, so every assertion can tell which one an
// operation reached: `a\b` beside a/b, and a backslash-bearing ancestor `d\e/f` beside
// d/e/f.
func backslashFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{"a", `d\e`, filepath.Join("d", "e")} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for path, content := range map[string]string{
		`a\b`:                        "backslash leaf",
		filepath.Join("a", "b"):      "slash leaf",
		filepath.Join(`d\e`, "f"):    "backslash ancestor",
		filepath.Join("d", "e", "f"): "slash ancestor",
	} {
		if err := os.WriteFile(filepath.Join(root, path), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func readNative(t *testing.T, root, rel string) string {
	t.Helper()
	f, err := Native.OpenNoFollowAt(root, rel)
	if err != nil {
		t.Fatalf("Native.OpenNoFollowAt(%q): %v", rel, err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func readDisk(t *testing.T, root, path string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, path)) //nolint:gosec // test fixture path
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

// TestNativeReadsTheExactBackslashSpelling is the walker-to-open boundary: the name a
// listing returned is the name reopened, and never its slash-separated look-alike.
func TestNativeReadsTheExactBackslashSpelling(t *testing.T) {
	root := backslashFixture(t)
	for rel, want := range map[string]string{
		`a\b`:   "backslash leaf",
		"a/b":   "slash leaf",
		`d\e/f`: "backslash ancestor",
		"d/e/f": "slash ancestor",
	} {
		if got := readNative(t, root, rel); got != want {
			t.Errorf("Native.OpenNoFollowAt(%q) read %q, want %q", rel, got, want)
		}
		if err := Native.StatNoFollowAt(root, rel); err != nil {
			t.Errorf("Native.StatNoFollowAt(%q) = %v, want present", rel, err)
		}
	}
}

// TestNativeAbsenceIsNotSatisfiedByTheSlashCounterpart keeps absence proof exact: a
// backslash name that does not exist is absent even when the slash path it resembles
// does, and the reverse.
func TestNativeAbsenceIsNotSatisfiedByTheSlashCounterpart(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "x", "y"), []byte("slash"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, `p\q`), []byte("backslash"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Native.StatNoFollowAt(root, `x\y`); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Native.StatNoFollowAt(`x\\y`) = %v, want os.ErrNotExist", err)
	}
	if err := Native.StatNoFollowAt(root, "p/q"); !errors.Is(err, os.ErrNotExist) && !errors.Is(err, ErrNotDirectory) {
		t.Errorf("Native.StatNoFollowAt(p/q) = %v, want absent", err)
	}
	if f, err := Native.OpenNoFollowAt(root, `x\y`); !errors.Is(err, os.ErrNotExist) {
		closeIf(f)
		t.Errorf("Native.OpenNoFollowAt(`x\\y`) = %v, want os.ErrNotExist", err)
	}
}

// TestNativeMutatesOnlyTheBackslashNode drives every worktree mutation through a
// backslash leaf and a backslash ancestor, and proves the slash-separated counterpart
// is untouched after each.
func TestNativeMutatesOnlyTheBackslashNode(t *testing.T) {
	root := backslashFixture(t)
	write := func(s string) func(io.Writer) error {
		return func(w io.Writer) error { _, err := w.Write([]byte(s)); return err }
	}
	requireCounterparts := func(step string) {
		t.Helper()
		if got := readDisk(t, root, filepath.Join("a", "b")); got != "slash leaf" {
			t.Fatalf("after %s a/b = %q, want it untouched", step, got)
		}
		if got := readDisk(t, root, filepath.Join("d", "e", "f")); got != "slash ancestor" {
			t.Fatalf("after %s d/e/f = %q, want it untouched", step, got)
		}
	}

	// Leaf at the root: replace, lstat, read back through the held descriptor.
	rootDir, err := Native.OpenParentDirNoFollow(root, `a\b`)
	if err != nil {
		t.Fatalf("Native.OpenParentDirNoFollow(`a\\b`): %v", err)
	}
	defer func() { _ = rootDir.Close() }()
	if err := Native.ReplaceFileAt(rootDir, `a\b`, 0o644, write("replaced leaf"), nil); err != nil {
		t.Fatalf("Native.ReplaceFileAt(`a\\b`): %v", err)
	}
	if got := readDisk(t, root, `a\b`); got != "replaced leaf" {
		t.Errorf("`a\\b` = %q, want replaced leaf", got)
	}
	if mode, _, err := Native.LstatAt(rootDir, `a\b`); err != nil || !mode.IsRegular() {
		t.Errorf("Native.LstatAt(`a\\b`) = %v, %v", mode, err)
	}
	of, err := Native.OpenFileAt(rootDir, `a\b`)
	if err != nil {
		t.Fatalf("Native.OpenFileAt(`a\\b`): %v", err)
	}
	b, _ := io.ReadAll(of)
	_ = of.Close()
	if string(b) != "replaced leaf" {
		t.Errorf("Native.OpenFileAt read %q", b)
	}
	requireCounterparts("replacing a backslash leaf")

	// Type change to a symlink and back out.
	if err := Native.RemoveAt(rootDir, `a\b`); err != nil {
		t.Fatalf("Native.RemoveAt(`a\\b`): %v", err)
	}
	if err := Native.ReplaceSymlinkAt(rootDir, `a\b`, `target\with\backslash`); err != nil {
		t.Fatalf("Native.ReplaceSymlinkAt(`a\\b`): %v", err)
	}
	if tgt, err := Native.ReadlinkAt(rootDir, `a\b`); err != nil || tgt != `target\with\backslash` {
		t.Errorf("Native.ReadlinkAt(`a\\b`) = %q, %v", tgt, err)
	}
	if err := Native.RemoveAt(rootDir, `a\b`); err != nil {
		t.Fatalf("Native.RemoveAt(`a\\b` symlink): %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, `a\b`)); !os.IsNotExist(err) {
		t.Errorf("`a\\b` survived its removal: %v", err)
	}
	requireCounterparts("removing a backslash leaf")

	// Directory create and empty-directory removal under a backslash name.
	sub, err := Native.MkdirAllAt(rootDir, `m\n`, 0o755)
	if err != nil {
		t.Fatalf("Native.MkdirAllAt(`m\\n`): %v", err)
	}
	_ = sub.Close()
	if fi, err := os.Lstat(filepath.Join(root, `m\n`)); err != nil || !fi.IsDir() {
		t.Errorf("`m\\n` is not a directory: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "m")); !os.IsNotExist(err) {
		t.Errorf("creating `m\\n` created m: %v", err)
	}
	if err := Native.RemoveDirAt(rootDir, `m\n`); err != nil {
		t.Errorf("Native.RemoveDirAt(`m\\n`): %v", err)
	}

	// Backslash-bearing ancestor: the parent is the `d\e` directory, not d/e.
	anc, err := Native.OpenParentDirNoFollow(root, `d\e/f`)
	if err != nil {
		t.Fatalf("Native.OpenParentDirNoFollow(`d\\e/f`): %v", err)
	}
	if err := Native.ReplaceFileAt(anc, "f", 0o644, write("replaced under ancestor"), nil); err != nil {
		t.Fatalf("Native.ReplaceFileAt under `d\\e`: %v", err)
	}
	_ = anc.Close()
	if got := readDisk(t, root, filepath.Join(`d\e`, "f")); got != "replaced under ancestor" {
		t.Errorf("`d\\e/f` = %q", got)
	}
	requireCounterparts("replacing under a backslash ancestor")

	// Creating a missing backslash ancestor makes exactly that directory.
	created, err := Native.MkdirParentAllNoFollow(root, `g\h/i\j`, 0o755)
	if err != nil {
		t.Fatalf("Native.MkdirParentAllNoFollow(`g\\h/i\\j`): %v", err)
	}
	if err := Native.ReplaceFileAt(created, `i\j`, 0o644, write("new"), nil); err != nil {
		t.Fatalf("Native.ReplaceFileAt(`i\\j`): %v", err)
	}
	_ = created.Close()
	if got := readDisk(t, root, filepath.Join(`g\h`, `i\j`)); got != "new" {
		t.Errorf("`g\\h/i\\j` = %q", got)
	}
	if _, err := os.Lstat(filepath.Join(root, "g")); !os.IsNotExist(err) {
		t.Errorf("creating `g\\h` created g: %v", err)
	}
	requireCounterparts("creating under a new backslash ancestor")
}

// TestNativeBackslashKeepsNoFollowConfinement proves admitting the character did not
// weaken the traversal: a backslash-named symlink is refused as an ancestor and as a
// leaf, so neither a read nor a write reaches its target.
func TestNativeBackslashKeepsNoFollowConfinement(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "f"), []byte("outside"), 0o644); err != nil {
		t.Fatal(err)
	}
	requireSymlinks(t, outside, filepath.Join(root, `s\l`))
	if err := os.Symlink(filepath.Join(outside, "f"), filepath.Join(root, `t\l`)); err != nil {
		t.Fatal(err)
	}

	if f, err := Native.OpenNoFollowAt(root, `s\l/f`); !IsSymlinkOpenRejection(err) {
		closeIf(f)
		t.Errorf("read through a backslash-named symlinked ancestor = %v, want a symlink rejection", err)
	}
	if f, err := Native.OpenNoFollowAt(root, `t\l`); !IsSymlinkOpenRejection(err) {
		closeIf(f)
		t.Errorf("read of a backslash-named symlink leaf = %v, want a symlink rejection", err)
	}
	if err := Native.StatNoFollowAt(root, `s\l/f`); !IsSymlinkOpenRejection(err) {
		t.Errorf("stat through a backslash-named symlinked ancestor = %v, want a symlink rejection", err)
	}
	if f, err := Native.MkdirParentAllNoFollow(root, `s\l/new`, 0o755); !IsSymlinkOpenRejection(err) {
		closeIf(f)
		t.Errorf("write parent through a backslash-named symlinked ancestor = %v, want a symlink rejection", err)
	}
	if f, err := Native.OpenParentDirNoFollow(root, `s\l/f`); !IsSymlinkOpenRejection(err) {
		closeIf(f)
		t.Errorf("delete parent through a backslash-named symlinked ancestor = %v, want a symlink rejection", err)
	}
	rootDir, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rootDir.Close() }()
	if f, err := Native.OpenFileAt(rootDir, `t\l`); !IsSymlinkOpenRejection(err) {
		closeIf(f)
		t.Errorf("Native.OpenFileAt on a backslash-named symlink = %v, want a symlink rejection", err)
	}
	if _, err := os.Lstat(filepath.Join(outside, "new")); !os.IsNotExist(err) {
		t.Errorf("a write escaped through the symlinked ancestor: %v", err)
	}
	if got := readDisk(t, outside, "f"); got != "outside" {
		t.Errorf("the outside file changed: %q", got)
	}
}
