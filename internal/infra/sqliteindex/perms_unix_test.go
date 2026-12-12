//go:build darwin || linux || freebsd

package sqliteindex_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"awarer/internal/domain/paths"
	"awarer/internal/infra/sqliteindex"
)

// TestOpenPrivatizesIndexFiles proves the worktree index database and its WAL/SHM
// sidecars are owner-private after Open, so index evidence does not rely on the
// parent directory's mode alone.
func TestOpenPrivatizesIndexFiles(t *testing.T) {
	dir := t.TempDir()
	idx := openIndex(t, dir)
	defer func() { _ = idx.Close() }()

	checked := 0
	for _, name := range sqliteindex.OwnedFiles() {
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil {
			continue // a sidecar (e.g. -wal/-shm) may not exist on every filesystem
		}
		checked++
		if got := info.Mode().Perm(); got != paths.FilePerm {
			t.Errorf("%s mode = %o, want %o (owner-private)", name, got, paths.FilePerm)
		}
	}
	if checked == 0 {
		t.Fatal("no owned index files found to check")
	}
}

// TestInspectUnavailableOnPermission relies on POSIX mode bits making the file
// unreadable; a Windows chmod only toggles the read-only attribute, so the
// witness lives with the other Unix permission tests.
func TestInspectUnavailableOnPermission(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses file permissions")
	}
	dir := t.TempDir()
	idx := openIndex(t, dir)
	_ = idx.Close()
	dbPath := filepath.Join(dir, sqliteindex.FileName)
	if err := os.Chmod(dbPath, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dbPath, 0o644) })

	// An unreadable index is an access problem, never a content judgment, so it must
	// be ErrUnavailable (non-repairable) — doctor must not delete on a permission error.
	if err := sqliteindex.Inspect(dir, false); !errors.Is(err, sqliteindex.ErrUnavailable) {
		t.Fatalf("Inspect unreadable index = %v, want ErrUnavailable", err)
	}
}

// TestRecoverCorruptRefusesUnreadableIndex proves an access failure is a refusal,
// not a corruption verdict: an index this process cannot read is left in place.
func TestRecoverCorruptRefusesUnreadableIndex(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses file permissions")
	}
	layout := paths.New(t.TempDir())
	if err := os.MkdirAll(layout.IndexesDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(layout.IndexesDir(), sqliteindex.FileName)
	if err := os.WriteFile(dbPath, []byte("unreadable, so its content is unknown"), 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dbPath, 0o600) })

	discarded, err := sqliteindex.RecoverCorrupt(layout)
	if discarded || !errors.Is(err, sqliteindex.ErrUnavailable) {
		t.Fatalf("RecoverCorrupt unreadable = (%v, %v), want (false, ErrUnavailable)", discarded, err)
	}
	if _, err := os.Lstat(dbPath); err != nil {
		t.Fatalf("unreadable index removed: %v", err)
	}
}
