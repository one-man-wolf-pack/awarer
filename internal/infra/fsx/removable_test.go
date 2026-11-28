package fsx

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// TestRemovableReaderAdmitsTheOwnersRemoval holds the reader a concurrent observer
// uses while the file's owner unlinks it. The unlink must succeed and take the name
// at once, the held handle must keep reading the bytes it opened, and an open that
// arrives afterwards must see a plain absence rather than an access failure.
func TestRemovableReaderAdmitsTheOwnersRemoval(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "token"), []byte("record"), 0o444); err != nil {
		t.Fatal(err)
	}
	f, err := OpenRemovableNoFollowAt(root, "token")
	if err != nil {
		t.Fatalf("OpenRemovableNoFollowAt: %v", err)
	}
	defer func() { _ = f.Close() }()

	dir, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	if err := RemoveAt(dir, "token"); err != nil {
		t.Fatalf("removing a file held by a removable reader: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "token")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("name after removal: Lstat err = %v, want not-exist", err)
	}
	got, err := io.ReadAll(f)
	if err != nil || string(got) != "record" {
		t.Fatalf("held reader after removal = %q, %v; want the bytes it opened", got, err)
	}
	if _, err := OpenRemovableNoFollowAt(root, "token"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("open after removal err = %v, want not-exist", err)
	}
}

// TestRemovableReaderKeepsTheNoFollowContract: sharing deletion widens what another
// process may do to the file, not what this open accepts. A symlinked final component
// is still refused, and a directory is still opened so its caller can refuse the kind
// itself.
func TestRemovableReaderKeepsTheNoFollowContract(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "target"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	d, err := OpenRemovableNoFollowAt(root, "dir")
	if err != nil {
		t.Fatalf("directory open err = %v, want the node for its caller to classify", err)
	}
	info, err := d.Stat()
	_ = d.Close()
	if err != nil || !info.IsDir() {
		t.Errorf("directory handle stat = %v, %v; want a directory", info, err)
	}
	for _, rel := range []string{"", "../escape", "/abs", `a\b`} {
		if _, err := OpenRemovableNoFollowAt(root, rel); !errors.Is(err, ErrUnsafeRelPath) {
			t.Errorf("OpenRemovableNoFollowAt(%q) err = %v, want ErrUnsafeRelPath", rel, err)
		}
	}
	requireSymlinks(t, "target", filepath.Join(root, "link"))
	if _, err := OpenRemovableNoFollowAt(root, "link"); !IsSymlinkOpenRejection(err) {
		t.Errorf("symlinked final component err = %v, want a symlink rejection", err)
	}
}

// TestReadBytesReplacementAdmitsAHeldReader holds the pointer reader a concurrent
// lookup uses while the owner replaces the pointer. The replacement must succeed, the
// held reader must finish reading the old bytes it opened, a fresh reader must get the
// complete new bytes, and no publisher temp may be left beside the name.
func TestReadBytesReplacementAdmitsAHeldReader(t *testing.T) {
	root := t.TempDir()
	if err := ReplaceReadBytesNoFollow(root, "keys/ab", "ptr.json", []byte(`{"id":"old-entry"}`), 0o644); err != nil {
		t.Fatalf("initial pointer: %v", err)
	}
	held, err := OpenRemovableNoFollowAt(root, "keys/ab/ptr.json")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	// Part of the old pointer is consumed before the replacement, the rest after it.
	head := make([]byte, 4)
	if _, err := io.ReadFull(held, head); err != nil {
		t.Fatal(err)
	}

	if err := ReplaceReadBytesNoFollow(root, "keys/ab", "ptr.json", []byte(`{"id":"new-entry-longer"}`), 0o644); err != nil {
		t.Fatalf("replacing a pointer a reader holds: %v", err)
	}
	rest, err := io.ReadAll(held)
	if err != nil || string(head)+string(rest) != `{"id":"old-entry"}` {
		t.Fatalf("held reader after replacement = %q, %v; want the old pointer it opened", string(head)+string(rest), err)
	}
	fresh, err := OpenRemovableNoFollowAt(root, "keys/ab/ptr.json")
	if err != nil {
		t.Fatalf("fresh open after replacement: %v", err)
	}
	got, err := io.ReadAll(fresh)
	_ = fresh.Close()
	if err != nil || string(got) != `{"id":"new-entry-longer"}` {
		t.Fatalf("fresh reader = %q, %v; want the complete new pointer", got, err)
	}
	ents, err := os.ReadDir(filepath.Join(root, "keys", "ab"))
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 1 || ents[0].Name() != "ptr.json" {
		t.Errorf("pointer directory holds %v, want only ptr.json", ents)
	}
}

// TestReadBytesReplacementKeepsItsRefusals: admitting readers changes no refusal. A
// directory at the name is not replaced, an unsafe name or a symlinked ancestor is
// refused, and every refusal leaves no temp behind.
func TestReadBytesReplacementKeepsItsRefusals(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "keys", "ptr.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ReplaceReadBytesNoFollow(root, "keys", "ptr.json", []byte("x"), 0o644); err == nil {
		t.Error("replacing a directory succeeded, want an error")
	}
	if fi, err := os.Lstat(filepath.Join(root, "keys", "ptr.json")); err != nil || !fi.IsDir() {
		t.Errorf("directory after refused replacement: %v, %v", fi, err)
	}
	ents, err := os.ReadDir(filepath.Join(root, "keys"))
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 1 {
		t.Errorf("refused replacement left %v, want only the directory", ents)
	}
	for _, name := range []string{"", "..", "a/b", `a\b`} {
		if err := ReplaceReadBytesNoFollow(root, "keys", name, []byte("x"), 0o644); !errors.Is(err, ErrUnsafeName) {
			t.Errorf("ReplaceReadBytesNoFollow name %q err = %v, want ErrUnsafeName", name, err)
		}
	}
	outside := t.TempDir()
	requireSymlinks(t, outside, filepath.Join(root, "linked"))
	if err := ReplaceReadBytesNoFollow(root, "linked", "ptr.json", []byte("x"), 0o644); err == nil {
		t.Error("replacement through a symlinked ancestor succeeded, want a refusal")
	}
	if ents, _ := os.ReadDir(outside); len(ents) != 0 {
		t.Errorf("replacement through a symlinked ancestor wrote %v outside the root", ents)
	}
}
