package lockfile

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"awarer/internal/infra/fsx"
)

// TestReleaseProceedsWhileAScannerReadsTheToken holds a token open through the same
// reader the scanner, gc and doctor use while its writer releases it. The release must
// succeed and leave nothing a collector would wait for, and the scanner's handle must
// still hold the complete record it opened — not a partial or unreadable one.
func TestReleaseProceedsWhileAScannerReadsTheToken(t *testing.T) {
	root := t.TempDir()
	locks := locksDirFor(root)
	now := time.Date(2026, 6, 24, 12, 0, 0, 0, time.UTC)
	live := func(int) bool { return true }
	lease, err := AcquirePresence(context.Background(), root, locks, OpCheckpoint, fixedOwner("host", 4321, now, live))
	if err != nil {
		t.Fatalf("AcquirePresence: %v", err)
	}
	rel, err := fsx.RelUnder(root, filepath.Join(locks, lease.name))
	if err != nil {
		t.Fatal(err)
	}
	reader, err := fsx.OpenRemovableNoFollowAt(root, rel)
	if err != nil {
		t.Fatalf("opening the token as a scanner does: %v", err)
	}
	defer func() { _ = reader.Close() }()

	if err := lease.Release(); err != nil {
		t.Fatalf("Release while a scanner reads the token: %v", err)
	}
	if lease.State() != LeaseReleased {
		t.Fatalf("lease state = %v, want released", lease.State())
	}
	if entries := scan(t, root, locks, now, "host", live); len(entries) != 0 {
		t.Fatalf("scan after release = %+v, want no writer left", entries)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("reading the released token through the held handle: %v", err)
	}
	if rec, err := Parse(data); err != nil || rec.PID != 4321 {
		t.Fatalf("held handle read %q (%v), want the complete record it opened", data, err)
	}
}

// TestVanishedUnparseableLeafIsNotAnUnknownLock: a publisher's temporary file read
// before its bytes arrive is unparseable, and it is gone once the token it carried is
// in place. A leaf that is confirmed missing protects nothing, so the scan must not
// report it as an unknown lock, which would make doctor --repair fail closed and gc
// refuse; one that is still present stays unknown, whatever its name.
func TestVanishedUnparseableLeafIsNotAnUnknownLock(t *testing.T) {
	root := t.TempDir()
	locks := locksDirFor(root)
	now := time.Date(2026, 6, 24, 12, 0, 0, 0, time.UTC)
	live := func(int) bool { return true }
	writeRawLock(t, locks, ".tmp-publishing", "")
	writeRawLock(t, locks, ".tmp-left-behind", "")
	entries, err := scanDir(root, locks, now, DefaultStaleAfter, "host", live, scanHooks{read: func(name string) {
		if name == ".tmp-publishing" {
			removeRawLock(t, locks, name)
		}
	}})
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(entries) != 1 || entries[0].Name != ".tmp-left-behind" || entries[0].State != EntryUnknown {
		t.Fatalf("scan = %+v, want only the present unparseable leaf, as unknown", entries)
	}
}

func writeRawLock(t *testing.T, locks, name, body string) {
	t.Helper()
	if err := os.MkdirAll(locks, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locks, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func removeRawLock(t *testing.T, locks, name string) {
	t.Helper()
	if err := os.Remove(filepath.Join(locks, name)); err != nil {
		t.Fatal(err)
	}
}
