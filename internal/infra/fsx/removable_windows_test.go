//go:build windows

package fsx

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TestOrdinaryReaderBlocksRemovalOnWindows is the contrast that makes the removable
// reader's witness meaningful here: an ordinary open does not share deletion, so the
// owner's unlink fails with a sharing violation while it is held. Without this the
// removable-reader test could pass on a platform where no reader ever blocked anything.
func TestOrdinaryReaderBlocksRemovalOnWindows(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "token")
	if err := os.WriteFile(p, []byte("record"), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	rmErr := RemoveAt(dir, "token")
	_ = f.Close()
	if !errors.Is(rmErr, windows.ERROR_SHARING_VIOLATION) {
		t.Fatalf("removal under an ordinary reader err = %v, want a sharing violation", rmErr)
	}
}

// TestRemovableReaderDoesNotAdmitReplacementOnWindows records the limit of delete
// sharing: a rename over the held file is still refused, because the replacement
// MoveFileEx performs does not proceed while the target is open at all.
func TestRemovableReaderDoesNotAdmitReplacementOnWindows(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{"target": "old", "next": "new"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f, err := OpenRemovableNoFollowAt(root, "target")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	mvErr := RenameAt(dir, "next", dir, "target")
	_ = f.Close()
	if !errors.Is(mvErr, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("replacing a file held by a removable reader err = %v, want access denied", mvErr)
	}
}

// TestReadBytesReplacementRefusesAnOrdinaryReaderOnWindows: the POSIX-semantics
// replacement proceeds only for a reader that shares deletion. An ordinary open
// still refuses it, visibly, with the old pointer intact and no temp left behind —
// no fallback replaces the name some other way.
func TestReadBytesReplacementRefusesAnOrdinaryReaderOnWindows(t *testing.T) {
	root := t.TempDir()
	if err := ReplaceReadBytesNoFollow(root, "keys", "ptr.json", []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, "keys", "ptr.json")
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	repErr := ReplaceReadBytesNoFollow(root, "keys", "ptr.json", []byte("new"), 0o644)
	_ = f.Close()
	if !errors.Is(repErr, windows.ERROR_ACCESS_DENIED) && !errors.Is(repErr, windows.ERROR_SHARING_VIOLATION) {
		t.Fatalf("replacement under an ordinary reader err = %v, want the native refusal", repErr)
	}
	if got, err := os.ReadFile(p); err != nil || string(got) != "old" {
		t.Errorf("pointer after refused replacement = %q, %v; want the old bytes", got, err)
	}
	if ents, _ := os.ReadDir(filepath.Join(root, "keys")); len(ents) != 1 {
		t.Errorf("refused replacement left %v, want only the pointer", ents)
	}
}

// holdDeletePending opens path for deletion and marks it delete-on-close without
// closing, leaving it in the state a concurrent removal passes through: still named,
// refusing every new open. The returned function completes the removal.
func holdDeletePending(t *testing.T, path string) func() {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.DELETE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatalf("opening %s for deletion: %v", path, err)
	}
	info := struct{ DeleteFile bool }{true}
	if err := windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		_ = windows.CloseHandle(h)
		t.Fatalf("marking %s delete-pending: %v", path, err)
	}
	closed := false
	done := func() {
		if !closed {
			closed = true
			_ = windows.CloseHandle(h)
		}
	}
	t.Cleanup(done)
	return done
}

// TestRemovableReaderReportsDeletePendingOnWindows: an open landing while another
// process's removal completes must say the file is going — ErrDeletePending, keeping
// the native status — rather than the bare access refusal the Win32 layer reports for
// both, which a lock scanner would have to treat as unknown protection.
func TestRemovableReaderReportsDeletePendingOnWindows(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "token")
	if err := os.WriteFile(p, []byte("record"), 0o644); err != nil {
		t.Fatal(err)
	}
	finish := holdDeletePending(t, p)
	if _, err := os.Open(p); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("ordinary open of a delete-pending file err = %v, want the indistinct access refusal", err)
	}
	_, err := OpenRemovableNoFollowAt(root, "token")
	if !errors.Is(err, ErrDeletePending) || !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("removable open of a delete-pending file err = %v, want ErrDeletePending with the native status", err)
	}
	if errors.Is(err, os.ErrNotExist) {
		t.Fatalf("delete-pending err = %v must not claim the name is already gone", err)
	}
	finish()
	if _, err := OpenRemovableNoFollowAt(root, "token"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("open after the removal completed err = %v, want not-exist", err)
	}
}
