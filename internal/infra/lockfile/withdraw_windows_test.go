//go:build windows

package lockfile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TestFailedWithdrawalIsReportedNotRepublished: a writer that finds a live collector
// removes its own presence token before waiting, and then republishes the same name.
// When that removal fails — here an ordinary reader, which does not share deletion,
// holds the token — the token is still a live writer on disk. The acquisition must
// say so, naming the token and the platform error, instead of discarding the failure
// and later colliding with its own leftover as an existing file or waiting out the
// timeout behind it.
func TestFailedWithdrawalIsReportedNotRepublished(t *testing.T) {
	root := t.TempDir()
	locks := locksDirFor(root)
	now := time.Date(2026, 6, 24, 12, 0, 0, 0, time.UTC)
	live := func(int) bool { return true }
	collector, err := AcquireExclusive(context.Background(), root, locks, CollectorLockName, OpGC, fixedOwner("host", 999, now, live))
	if err != nil {
		t.Fatalf("seed collector: %v", err)
	}
	defer func() { _ = collector.Release() }()

	// The collector's liveness is probed after the writer has published its token and
	// before it withdraws it; hold the token there through an ordinary open.
	var held []*os.File
	t.Cleanup(func() {
		for _, f := range held {
			_ = f.Close()
		}
	})
	owner := fixedOwner("host", 4321, now, func(int) bool {
		if len(held) == 0 {
			entries, err := os.ReadDir(locks)
			if err != nil {
				t.Errorf("listing locks: %v", err)
				return true
			}
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), string(OpCheckpoint)+"-") {
					f, err := os.Open(filepath.Join(locks, e.Name()))
					if err != nil {
						t.Errorf("holding the writer token: %v", err)
						return true
					}
					held = append(held, f)
				}
			}
		}
		return true
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	start := time.Now()
	_, err = AcquirePresence(ctx, root, locks, OpCheckpoint, owner)
	if len(held) != 1 {
		t.Fatalf("held %d writer tokens, want exactly the one this acquisition published", len(held))
	}
	if err == nil || errors.Is(err, ErrLockTimeout) || errors.Is(err, os.ErrExist) {
		t.Fatalf("AcquirePresence err = %v, want the failed withdrawal reported at once", err)
	}
	if !strings.Contains(err.Error(), "withdrawing presence lock") || !strings.Contains(err.Error(), filepath.Base(held[0].Name())) {
		t.Errorf("err = %v, want it to name the withdrawal and the token", err)
	}
	if time.Since(start) > 10*time.Second {
		t.Errorf("acquisition took %v, want it to stop instead of waiting", time.Since(start))
	}
}

// TestScanOmitsADeletePendingToken: a token caught in the last instant of its
// writer's release refuses every open, and the Win32 layer reports that as an access
// refusal. Reading it as an unknown lock made doctor --repair fail closed against a
// writer that had already finished; the scan must omit it as released.
func TestScanOmitsADeletePendingToken(t *testing.T) {
	root := t.TempDir()
	locks := locksDirFor(root)
	now := time.Date(2026, 6, 24, 12, 0, 0, 0, time.UTC)
	live := func(int) bool { return true }
	lease, err := AcquirePresence(context.Background(), root, locks, OpCheckpoint, fixedOwner("host", 4321, now, live))
	if err != nil {
		t.Fatalf("AcquirePresence: %v", err)
	}
	p := filepath.Join(locks, lease.name)
	// The token is published read-only; deletion of it needs the attribute cleared,
	// as os.Remove itself does before deleting.
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	h := openForDeletion(t, p)
	defer func() { _ = windows.CloseHandle(h) }()
	if entries := scan(t, root, locks, now, "host", live); len(entries) != 0 {
		t.Fatalf("scan of a delete-pending token = %+v, want it omitted as released", entries)
	}
	if state, detail, err := WriterPresent(root, locks, now, DefaultStaleAfter, "host", live); err != nil || state != 0 {
		t.Fatalf("WriterPresent = %v %q %v, want no writer", state, detail, err)
	}
}

func openForDeletion(t *testing.T, path string) windows.Handle {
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
	return h
}
