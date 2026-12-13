package fsx

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// The native name rule differs from the store rule in exactly one place: a backslash
// inside a component, which a Unix worktree may legally hold and Windows reads as its
// separator. Everything else either rule refuses, both refuse.

// TestNativeRelRefusesWhatEveryPlatformRefuses pins the refusals the native rule shares
// with the store rule on every platform, so admitting a Unix backslash cannot have
// admitted an empty, absolute, or traversing path along with it.
func TestNativeRelRefusesWhatEveryPlatformRefuses(t *testing.T) {
	for _, rel := range []string{"", "/", "/abs", "/abs/x", ".", "..", "a/..", "../a", "a/../b", "a/./b", "./a", "a//b", "a/", "/a\\b"} {
		if err := checkNativeRel(rel); !errors.Is(err, ErrUnsafeRelPath) {
			t.Errorf("checkNativeRel(%q) = %v, want ErrUnsafeRelPath", rel, err)
		}
		if err := checkRel(rel); !errors.Is(err, ErrUnsafeRelPath) {
			t.Errorf("checkRel(%q) = %v, want ErrUnsafeRelPath", rel, err)
		}
	}
	for _, name := range []string{"", ".", "..", "a/b"} {
		if err := checkNativeName(name); !errors.Is(err, ErrUnsafeName) {
			t.Errorf("checkNativeName(%q) = %v, want ErrUnsafeName", name, err)
		}
	}
	for _, rel := range []string{"a", "a/b", "dir/sub/file.txt", "a b/c"} {
		if err := checkNativeRel(rel); err != nil {
			t.Errorf("checkNativeRel(%q) = %v, want accepted", rel, err)
		}
	}
}

// TestNativeRelBackslashFollowsTheHost is the one difference: a backslash is part of a
// Unix component and refused where it is the separator.
func TestNativeRelBackslashFollowsTheHost(t *testing.T) {
	for _, rel := range []string{`a\b`, `d\e/f`, `x\`, `\`, `top/\lead`} {
		err := checkNativeRel(rel)
		if runtime.GOOS == "windows" {
			if !errors.Is(err, ErrUnsafeRelPath) {
				t.Errorf("checkNativeRel(%q) on Windows = %v, want ErrUnsafeRelPath", rel, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("checkNativeRel(%q) = %v, want a Unix backslash accepted as an ordinary character", rel, err)
		}
	}
	if err := checkNativeRel("C:/x"); (runtime.GOOS == "windows") != errors.Is(err, ErrUnsafeRelPath) {
		t.Errorf("checkNativeRel(C:/x) = %v: want a volume refused on Windows and a name accepted elsewhere", err)
	}
	err := checkNativeName(`a\b`)
	if runtime.GOOS == "windows" && !errors.Is(err, ErrUnsafeName) {
		t.Errorf("checkNativeName(`a\\b`) on Windows = %v, want ErrUnsafeName", err)
	}
	if runtime.GOOS != "windows" && err != nil {
		t.Errorf("checkNativeName(`a\\b`) = %v, want accepted", err)
	}
}

// TestStoreRuleStillRefusesBackslash is the control: the store operations keep their
// own rule on every platform, whatever the native rule admits.
func TestStoreRuleStillRefusesBackslash(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "plain"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.WriteFile(filepath.Join(root, `a\b`), []byte("bs"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dir, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()

	relCalls := map[string]func() error{
		"OpenNoFollowAt":         func() error { f, err := OpenNoFollowAt(root, `a\b`); closeIf(f); return err },
		"OpenRegularNoFollowAt":  func() error { f, err := OpenRegularNoFollowAt(root, `a\b`); closeIf(f); return err },
		"StatNoFollowAt":         func() error { return StatNoFollowAt(root, `a\b`) },
		"CheckNoSymlinkPath":     func() error { return CheckNoSymlinkPath(root, `a\b`) },
		"MkdirAllNoFollow":       func() error { f, err := MkdirAllNoFollow(root, `n\m`, 0o755); closeIf(f); return err },
		"MkdirAllAt":             func() error { f, err := MkdirAllAt(dir, `n\m`, 0o755); closeIf(f); return err },
		"OpenDirNoFollow":        func() error { f, err := OpenDirNoFollow(root, `n\m`); closeIf(f); return err },
		"OpenParentDirNoFollow":  func() error { f, err := OpenParentDirNoFollow(root, `n\m/leaf`); closeIf(f); return err },
		"MkdirParentAllNoFollow": func() error { f, err := MkdirParentAllNoFollow(root, `n\m/leaf`, 0o755); closeIf(f); return err },
	}
	for name, call := range relCalls {
		if err := call(); !errors.Is(err, ErrUnsafeRelPath) {
			t.Errorf("store %s with a backslash = %v, want ErrUnsafeRelPath", name, err)
		}
	}
	leafCalls := map[string]func() error{
		"LstatAt":     func() error { _, _, err := LstatAt(dir, `a\b`); return err },
		"OpenFileAt":  func() error { f, err := OpenFileAt(dir, `a\b`); closeIf(f); return err },
		"ReadlinkAt":  func() error { _, err := ReadlinkAt(dir, `a\b`); return err },
		"RemoveAt":    func() error { return RemoveAt(dir, `a\b`) },
		"RemoveDirAt": func() error { return RemoveDirAt(dir, `a\b`) },
		"RenameAt":    func() error { return RenameAt(dir, "plain", dir, `a\b`) },
		"ReplaceFileAt": func() error {
			return ReplaceFileAt(dir, `a\b`, 0o644, func(w io.Writer) error { _, err := w.Write([]byte("new")); return err }, nil)
		},
		"ReplaceSymlinkAt": func() error { return ReplaceSymlinkAt(dir, `a\b`, "plain") },
		"PublishBytesAt":   func() error { return PublishBytesAt(dir, `a\b`, []byte("new"), 0o644) },
	}
	for name, call := range leafCalls {
		if err := call(); !errors.Is(err, ErrUnsafeName) {
			t.Errorf("store %s with a backslash = %v, want ErrUnsafeName", name, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(root, "n")); !os.IsNotExist(err) {
		t.Errorf("a refused store call created a directory: %v", err)
	}
	if runtime.GOOS != "windows" {
		if b, err := os.ReadFile(filepath.Join(root, `a\b`)); err != nil || string(b) != "bs" {
			t.Errorf("a refused store call disturbed the backslash file: %q, %v", b, err)
		}
	}
}

// TestNativeOperationsServeOrdinaryNames proves the native boundary is the same
// root-anchored machinery for an ordinary worktree name on every platform: it reads,
// stats, creates, replaces and removes the named node and nothing else.
func TestNativeOperationsServeOrdinaryNames(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "d", "e"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "d", "e", "f"), []byte("payload"), 0o644); err != nil {
		t.Fatal(err)
	}

	f, err := Native.OpenNoFollowAt(root, "d/e/f")
	if err != nil {
		t.Fatalf("Native.OpenNoFollowAt: %v", err)
	}
	got, _ := io.ReadAll(f)
	_ = f.Close()
	if string(got) != "payload" {
		t.Errorf("read %q, want payload", got)
	}
	if err := Native.StatNoFollowAt(root, "d/e/f"); err != nil {
		t.Errorf("Native.StatNoFollowAt present: %v", err)
	}
	if err := Native.StatNoFollowAt(root, "d/e/missing"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Native.StatNoFollowAt absent = %v, want os.ErrNotExist", err)
	}

	parent, err := Native.MkdirParentAllNoFollow(root, "new/sub/leaf", 0o755)
	if err != nil {
		t.Fatalf("Native.MkdirParentAllNoFollow: %v", err)
	}
	if err := Native.ReplaceFileAt(parent, "leaf", 0o644, func(w io.Writer) error {
		_, err := w.Write([]byte("fresh"))
		return err
	}, nil); err != nil {
		t.Fatalf("Native.ReplaceFileAt: %v", err)
	}
	if mode, _, err := Native.LstatAt(parent, "leaf"); err != nil || !mode.IsRegular() {
		t.Errorf("Native.LstatAt = %v, %v; want a regular file", mode, err)
	}
	of, err := Native.OpenFileAt(parent, "leaf")
	if err != nil {
		t.Fatalf("Native.OpenFileAt: %v", err)
	}
	got, _ = io.ReadAll(of)
	_ = of.Close()
	if !bytes.Equal(got, []byte("fresh")) {
		t.Errorf("installed %q, want fresh", got)
	}
	sub, err := Native.MkdirAllAt(parent, "child", 0o755)
	if err != nil {
		t.Fatalf("Native.MkdirAllAt: %v", err)
	}
	_ = sub.Close()
	if err := Native.RemoveDirAt(parent, "child"); err != nil {
		t.Errorf("Native.RemoveDirAt: %v", err)
	}
	if err := Native.RemoveAt(parent, "leaf"); err != nil {
		t.Errorf("Native.RemoveAt: %v", err)
	}
	_ = parent.Close()

	reopened, err := Native.OpenParentDirNoFollow(root, "d/e/f")
	if err != nil {
		t.Fatalf("Native.OpenParentDirNoFollow: %v", err)
	}
	_ = reopened.Close()
	if b, err := os.ReadFile(filepath.Join(root, "d", "e", "f")); err != nil || string(b) != "payload" {
		t.Errorf("an unrelated file changed: %q, %v", b, err)
	}
}

// TestNativeRefusesWhatEveryPlatformRefusesAtTheOperations carries the shared
// refusals through the exported operations, not only the validator.
func TestNativeRefusesWhatEveryPlatformRefusesAtTheOperations(t *testing.T) {
	root := t.TempDir()
	dir, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	for _, rel := range []string{"", "/abs", "..", "a/../b", "a//b"} {
		if f, err := Native.OpenNoFollowAt(root, rel); !errors.Is(err, ErrUnsafeRelPath) {
			closeIf(f)
			t.Errorf("Native.OpenNoFollowAt(%q) = %v, want ErrUnsafeRelPath", rel, err)
		}
		if f, err := Native.MkdirParentAllNoFollow(root, rel, 0o755); !errors.Is(err, ErrUnsafeRelPath) {
			closeIf(f)
			t.Errorf("Native.MkdirParentAllNoFollow(%q) = %v, want ErrUnsafeRelPath", rel, err)
		}
	}
	for _, name := range []string{"", ".", "..", "a/b"} {
		if err := Native.RemoveAt(dir, name); !errors.Is(err, ErrUnsafeName) {
			t.Errorf("Native.RemoveAt(%q) = %v, want ErrUnsafeName", name, err)
		}
	}
}

// TestNativeOnWindowsKeepsBackslashASeparator proves the native boundary does not remap
// a recorded backslash into a different Windows target: the spelling is refused before
// any filesystem access, and the similarly spelled slash path is left alone.
func TestNativeOnWindowsKeepsBackslashASeparator(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the separator half of the native rule runs on Windows")
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "a", "b"), []byte("slash"), 0o644); err != nil {
		t.Fatal(err)
	}
	if f, err := Native.OpenNoFollowAt(root, `a\b`); !errors.Is(err, ErrUnsafeRelPath) {
		closeIf(f)
		t.Errorf("Native.OpenNoFollowAt(`a\\b`) = %v, want ErrUnsafeRelPath", err)
	}
	if err := Native.StatNoFollowAt(root, `a\b`); !errors.Is(err, ErrUnsafeRelPath) {
		t.Errorf("Native.StatNoFollowAt(`a\\b`) = %v, want ErrUnsafeRelPath", err)
	}
	if f, err := Native.OpenParentDirNoFollow(root, `a\b`); !errors.Is(err, ErrUnsafeRelPath) {
		closeIf(f)
		t.Errorf("Native.OpenParentDirNoFollow(`a\\b`) = %v, want ErrUnsafeRelPath", err)
	}
	if f, err := Native.MkdirParentAllNoFollow(root, `n\m/leaf`, 0o755); !errors.Is(err, ErrUnsafeRelPath) {
		closeIf(f)
		t.Errorf("Native.MkdirParentAllNoFollow(`n\\m/leaf`) = %v, want ErrUnsafeRelPath", err)
	}
	dir, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	if err := Native.RemoveAt(dir, `a\b`); !errors.Is(err, ErrUnsafeName) {
		t.Errorf("Native.RemoveAt(`a\\b`) = %v, want ErrUnsafeName", err)
	}
	if err := Native.ReplaceFileAt(dir, `a\b`, 0o644, func(w io.Writer) error { _, err := w.Write([]byte("x")); return err }, nil); !errors.Is(err, ErrUnsafeName) {
		t.Errorf("Native.ReplaceFileAt(`a\\b`) = %v, want ErrUnsafeName", err)
	}
	if f, err := Native.MkdirAllAt(dir, `n\m`, 0o755); !errors.Is(err, ErrUnsafeRelPath) {
		closeIf(f)
		t.Errorf("Native.MkdirAllAt(`n\\m`) = %v, want ErrUnsafeRelPath", err)
	}
	if b, err := os.ReadFile(filepath.Join(root, "a", "b")); err != nil || string(b) != "slash" {
		t.Errorf("the slash-separated counterpart changed: %q, %v", b, err)
	}
	if _, err := os.Lstat(filepath.Join(root, "n")); !os.IsNotExist(err) {
		t.Errorf("a refused native call created a directory: %v", err)
	}
}

func closeIf(f *os.File) {
	if f != nil {
		_ = f.Close()
	}
}

// TestNativeRuleRefusesNamesWindowsCannotAddress covers every component Windows would
// refuse or address as some other name, through both the relative-path and the leaf
// check, and keeps the classification sentinels. Off Windows each one is an ordinary
// name, and the store rule is unchanged everywhere.
func TestNativeRuleRefusesNamesWindowsCannotAddress(t *testing.T) {
	names := []string{
		`a\b`, "C:", "a:b", "a<b", "a>b", `a"b`, "a|b", "a?b", "a*b", "a\x01b", "a\x1fb",
		"trail.", "trail ", "CON", "con", "NUL", "aux", "COM1", "lpt9", "CONIN$",
	}
	// A reserved name with an extension ("CON.txt") is the host's own answer — an
	// ordinary name since Windows 11 — so it is left to filepath.Localize and not
	// asserted either way here.
	for _, name := range names {
		relErr := checkNativeRel("dir/" + name)
		leafErr := checkNativeName(name)
		if runtime.GOOS != "windows" {
			if relErr != nil || leafErr != nil {
				t.Errorf("%q off Windows: rel %v, leaf %v; want an ordinary name", name, relErr, leafErr)
			}
			continue
		}
		var ne *NativeNameError
		if !errors.Is(relErr, ErrUnsafeRelPath) || !errors.As(relErr, &ne) || ne.Name != name || ne.Problem == "" {
			t.Errorf("checkNativeRel(dir/%q) = %v; want ErrUnsafeRelPath naming the component and its problem", name, relErr)
		}
		if !errors.Is(leafErr, ErrUnsafeName) {
			t.Errorf("checkNativeName(%q) = %v; want ErrUnsafeName", name, leafErr)
		}
	}
	for _, name := range []string{"a.b", "con1", "CONx", "console", ".hidden", "a b", "a..b", "é"} {
		if err := checkNativeRel("dir/" + name); err != nil {
			t.Errorf("checkNativeRel(dir/%q) = %v; want an ordinary name accepted", name, err)
		}
	}
	for _, name := range []string{"CON", "trail.", "a?b"} {
		if err := checkLeafName(name); err != nil {
			t.Errorf("store checkLeafName(%q) = %v; the store rule must stay unchanged", name, err)
		}
	}
}
