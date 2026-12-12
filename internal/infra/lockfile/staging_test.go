package lockfile

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// errSharingViolation is Windows' ERROR_SHARING_VIOLATION: removing a file another
// handle holds open without delete sharing.
const errSharingViolation = syscall.Errno(32)

// stagingDirFor is where publishToken stages token bytes for a root.
func stagingDirFor(root string) string { return StagingDir(locksDirFor(root)) }

// replaceWriteStaged swaps the staged-bytes writer for one test.
func replaceWriteStaged(t *testing.T, fn func(io.Writer, []byte) error) {
	t.Helper()
	prev := writeStaged
	writeStaged = fn
	t.Cleanup(func() { writeStaged = prev })
}

// dirNames lists dir's entry names, treating an absent dir as empty.
func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("reading %s: %v", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// tokenNames lists the locks directory without its staging directory: what a scanner
// may read as protection.
func tokenNames(t *testing.T, locks string) []string {
	t.Helper()
	var out []string
	for _, name := range dirNames(t, locks) {
		if name != StagingDirName {
			out = append(out, name)
		}
	}
	return out
}

// TestUnpublishedStagingIsNotWriterProtection is the AUD-012 witness. A real writer
// publication is held while its staged file is empty, and again while it is half
// written. Meanwhile the locks directory must show nothing — no unknown lock — so a
// collector scanning for writers is neither refused nor blocked, and takes exclusive
// access: the writer has not started protected work. Once the publication resumes,
// the installed token meets the existing handshake: the writer sees the held collector,
// withdraws, and republishes (observed as a second staged write) without having
// returned, and only acquires after the collector releases. The two never overlap.
func TestUnpublishedStagingIsNotWriterProtection(t *testing.T) {
	for _, tc := range []struct {
		name    string
		written func(data []byte) []byte
	}{
		{"empty", func([]byte) []byte { return nil }},
		{"partial", func(data []byte) []byte { return data[:len(data)/2] }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			locks := locksDirFor(root)
			now := time.Date(2026, 6, 24, 12, 0, 0, 0, time.UTC)
			live := func(int) bool { return true }

			paused := make(chan struct{})
			resume := make(chan struct{})
			republished := make(chan struct{})
			var writes atomic.Int32
			replaceWriteStaged(t, func(w io.Writer, data []byte) error {
				if !bytes.Contains(data, []byte(`"checkpoint"`)) {
					_, err := w.Write(data) // the collector's own token on the file-token backend
					return err
				}
				switch writes.Add(1) {
				case 1:
					head := tc.written(data)
					if _, err := w.Write(head); err != nil {
						return err
					}
					close(paused)
					<-resume
					_, err := w.Write(data[len(head):])
					return err
				case 2:
					close(republished)
				}
				_, err := w.Write(data)
				return err
			})

			type result struct {
				lease *Lease
				err   error
			}
			done := make(chan result, 1)
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				l, err := AcquirePresence(ctx, root, locks, OpCheckpoint, fixedOwner("host", 4321, now, live))
				done <- result{l, err}
			}()
			<-paused

			state, detail, err := WriterPresent(root, locks, now, DefaultStaleAfter, "host", live)
			if err != nil || state != 0 {
				t.Fatalf("WriterPresent during staging = %v %q %v, want no writer", state, detail, err)
			}
			if got := tokenNames(t, locks); len(got) != 0 {
				t.Fatalf("locks dir shows unpublished staging: %v", got)
			}
			entries, err := ScanDir(root, locks, now, DefaultStaleAfter, "host", live)
			if err != nil || len(entries) != 0 {
				t.Fatalf("scan during staging = %+v, %v; want nothing", entries, err)
			}
			staged := dirNames(t, stagingDirFor(root))
			if len(staged) != 1 || !strings.HasPrefix(staged[0], ".tmp-") {
				t.Fatalf("staging dir = %v, want the one paused publication", staged)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			collector, err := AcquireCollectorExclusive(ctx, root, locks, OpDoctorRepair, fixedOwner("host", 5000, now, live))
			if err != nil {
				t.Fatalf("collector during unpublished staging: %v", err)
			}

			close(resume)
			<-republished
			select {
			case r := <-done:
				t.Fatalf("writer acquired while the collector held exclusive access: %v", r.err)
			default:
			}
			if err := collector.Release(); err != nil {
				t.Fatalf("release collector: %v", err)
			}
			r := <-done
			if r.err != nil {
				t.Fatalf("writer after collector release: %v", r.err)
			}
			if err := r.lease.Release(); err != nil {
				t.Fatalf("release writer: %v", err)
			}
			if left := dirNames(t, stagingDirFor(root)); len(left) != 0 {
				t.Fatalf("publication left staging behind: %v", left)
			}
		})
	}
}

// TestPublishTempInLocksStaysUnknown is the negative control: a publisher-looking
// empty file already inside the locks directory — a remnant of the old in-place
// staging, or anything else — is not proved unpublished, so it remains an unknown lock
// that blocks the collector and is left on disk.
func TestPublishTempInLocksStaysUnknown(t *testing.T) {
	root := t.TempDir()
	locks := locksDirFor(root)
	now := time.Date(2026, 6, 24, 12, 0, 0, 0, time.UTC)
	live := func(int) bool { return true }
	writeRawLock(t, locks, ".tmp-123-4", "")

	state, _, err := WriterPresent(root, locks, now, DefaultStaleAfter, "host", live)
	if err != nil || state != EntryUnknown {
		t.Fatalf("WriterPresent = %v, %v; want unknown", state, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := AcquireCollectorExclusive(ctx, root, locks, OpDoctorRepair, fixedOwner("host", 5000, now, live)); !errors.Is(err, ErrLockUnknown) {
		t.Fatalf("AcquireCollectorExclusive err = %v, want ErrLockUnknown", err)
	}
	if _, err := os.Stat(filepath.Join(locks, ".tmp-123-4")); err != nil {
		t.Fatalf("unknown lock must stay on disk: %v", err)
	}
}

// TestAbandonedStagingIsNotProtection: a staged file a crashed publisher left in the
// lock staging directory is temp state, not a lock. Writers and collectors proceed
// past it, and lock acquisition leaves it to the temp-artifact lifecycle.
func TestAbandonedStagingIsNotProtection(t *testing.T) {
	root := t.TempDir()
	locks := locksDirFor(root)
	now := time.Date(2026, 6, 24, 12, 0, 0, 0, time.UTC)
	live := func(int) bool { return true }
	stage := stagingDirFor(root)
	if err := os.MkdirAll(stage, 0o700); err != nil {
		t.Fatal(err)
	}
	abandoned := filepath.Join(stage, ".tmp-99-1")
	if err := os.WriteFile(abandoned, []byte(`{"schema_vers`), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	collector, err := AcquireCollectorExclusive(ctx, root, locks, OpDoctorRepair, fixedOwner("host", 5000, now, live))
	if err != nil {
		t.Fatalf("collector past abandoned staging: %v", err)
	}
	if err := collector.Release(); err != nil {
		t.Fatal(err)
	}
	writer, err := AcquirePresence(ctx, root, locks, OpRun, fixedOwner("host", 4321, now, live))
	if err != nil {
		t.Fatalf("writer past abandoned staging: %v", err)
	}
	if err := writer.Release(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(abandoned); err != nil {
		t.Fatalf("lock acquisition must not touch temp state: %v", err)
	}
}

// TestLostStagedFileFailsPublication: when the staged file is removed before it is
// linked — cleanup took it as an orphan — the publication fails and nothing is
// installed, so the writer never starts protected work on a token that is not there.
func TestLostStagedFileFailsPublication(t *testing.T) {
	root := t.TempDir()
	locks := locksDirFor(root)
	now := time.Date(2026, 6, 24, 12, 0, 0, 0, time.UTC)
	var removeErr error
	replaceWriteStaged(t, func(w io.Writer, data []byte) error {
		for _, name := range dirNames(t, stagingDirFor(root)) {
			if err := os.Remove(filepath.Join(stagingDirFor(root), name)); err != nil {
				removeErr = err
			}
		}
		_, err := w.Write(data)
		return err
	})
	_, err := AcquirePresence(context.Background(), root, locks, OpCheckpoint, fixedOwner("host", 4321, now, func(int) bool { return true }))
	if removeErr != nil {
		if runtime.GOOS == "windows" && errors.Is(removeErr, errSharingViolation) {
			// Only the expected denial of removing a file another handle holds open skips;
			// the branch stays untested here, not impossible: the staged file is closed
			// before the link, and a removal in that window still fails the publication.
			t.Skipf("skipped: Windows denies removing the open staged file: %v", removeErr)
		}
		t.Fatalf("removing staged file: %v", removeErr)
	}
	if err == nil || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("AcquirePresence err = %v, want a not-exist publication failure", err)
	}
	if got := tokenNames(t, locks); len(got) != 0 {
		t.Fatalf("a lost staged file published %v", got)
	}
}

// TestUnusableStagingFailsClosed: the staging name is recognized only as a real
// directory. A file or a symbolic link in its place cannot be staged through, so
// acquisition fails without installing a token, and the scanner reads the impostor as
// the unknown lock it is: a writer check and a collector both refuse it, and nothing
// removes it.
func TestUnusableStagingFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name  string
		plant func(t *testing.T, stage string)
	}{
		{"file", func(t *testing.T, stage string) {
			if err := os.WriteFile(stage, []byte("not a directory"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"symlink to a directory", func(t *testing.T, stage string) {
			target := t.TempDir()
			if err := os.Symlink(target, stage); err != nil {
				t.Skipf("cannot create a symbolic link here: %v", err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			locks := locksDirFor(root)
			now := time.Date(2026, 6, 24, 12, 0, 0, 0, time.UTC)
			live := func(int) bool { return true }
			if err := os.MkdirAll(locks, 0o700); err != nil {
				t.Fatal(err)
			}
			tc.plant(t, stagingDirFor(root))

			if err := publishToken(root, locks, "run-x.lock", []byte("{}")); err == nil {
				t.Fatal("publishToken staged through an impostor staging entry")
			}
			if got := tokenNames(t, locks); len(got) != 0 {
				t.Fatalf("failed staging installed %v", got)
			}
			state, _, err := WriterPresent(root, locks, now, DefaultStaleAfter, "host", live)
			if err != nil || state != EntryUnknown {
				t.Fatalf("WriterPresent = %v, %v; want the impostor as an unknown lock", state, err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if _, err := AcquireCollectorExclusive(ctx, root, locks, OpDoctorRepair, fixedOwner("host", 5000, now, live)); err == nil {
				t.Fatal("collector acquired past an impostor staging entry")
			}
			if _, err := os.Lstat(stagingDirFor(root)); err != nil {
				t.Fatalf("the impostor must stay on disk: %v", err)
			}
		})
	}
}

// TestRecognizedStagingIsNotALock: a real staging directory, whatever it holds, is
// not a lock entry; a directory under any other name still is.
func TestRecognizedStagingIsNotALock(t *testing.T) {
	root := t.TempDir()
	locks := locksDirFor(root)
	now := time.Date(2026, 6, 24, 12, 0, 0, 0, time.UTC)
	live := func(int) bool { return true }
	if err := os.MkdirAll(filepath.Join(stagingDirFor(root), "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stagingDirFor(root), ".tmp-1-1"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	entries, err := ScanDir(root, locks, now, DefaultStaleAfter, "host", live)
	if err != nil || len(entries) != 0 {
		t.Fatalf("scan = %+v, %v; want the staging directory unlisted", entries, err)
	}
	if err := os.Mkdir(filepath.Join(locks, "staging-old"), 0o700); err != nil {
		t.Fatal(err)
	}
	entries, err = ScanDir(root, locks, now, DefaultStaleAfter, "host", live)
	if err != nil || len(entries) != 1 || entries[0].State != EntryUnknown {
		t.Fatalf("scan = %+v, %v; want another directory as an unknown lock", entries, err)
	}
}

// TestLockAcquisitionDoesNotNeedStoreTemp: staging is lock-local, so a store temp
// directory that is unusable — here a file in its place, standing in for one that is
// unwritable or on another filesystem — does not stop an otherwise valid writer or
// collector acquisition.
func TestLockAcquisitionDoesNotNeedStoreTemp(t *testing.T) {
	root := t.TempDir()
	locks := locksDirFor(root)
	now := time.Date(2026, 6, 24, 12, 0, 0, 0, time.UTC)
	live := func(int) bool { return true }
	store := filepath.Join(root, ".awa", "store")
	if err := os.MkdirAll(store, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store, "tmp"), []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	writer, err := AcquirePresence(ctx, root, locks, OpCheckpoint, fixedOwner("host", 4321, now, live))
	if err != nil {
		t.Fatalf("writer with an unusable store temp: %v", err)
	}
	if err := writer.Release(); err != nil {
		t.Fatal(err)
	}
	collector, err := AcquireCollectorExclusive(ctx, root, locks, OpDoctorRepair, fixedOwner("host", 5000, now, live))
	if err != nil {
		t.Fatalf("collector with an unusable store temp: %v", err)
	}
	if err := collector.Release(); err != nil {
		t.Fatal(err)
	}
}

// TestPublishTokenNeverReplaces: installing over an existing name fails as an existing
// file, keeps the original bytes, and removes the staged copy.
func TestPublishTokenNeverReplaces(t *testing.T) {
	root := t.TempDir()
	locks := locksDirFor(root)
	if err := publishToken(root, locks, "x.lock", []byte("first")); err != nil {
		t.Fatalf("first publish: %v", err)
	}
	if err := publishToken(root, locks, "x.lock", []byte("second")); !errors.Is(err, os.ErrExist) {
		t.Fatalf("second publish err = %v, want ErrExist", err)
	}
	got, err := os.ReadFile(filepath.Join(locks, "x.lock"))
	if err != nil || string(got) != "first" {
		t.Fatalf("token = %q, %v; want the original bytes", got, err)
	}
	if left := dirNames(t, stagingDirFor(root)); len(left) != 0 {
		t.Fatalf("staging left behind: %v", left)
	}
}

// TestWritersAndCollectorsNeverOverlap is a bounded race over real staged publication:
// writers and collectors acquire repeatedly against each other. No acquisition may see
// a publisher's staging as an unknown lock, and a collector's exclusive section never
// overlaps a writer's protected section.
func TestWritersAndCollectorsNeverOverlap(t *testing.T) {
	root := t.TempDir()
	locks := locksDirFor(root)
	live := func(int) bool { return true }
	const writers, rounds = 4, 25

	var writing, collecting atomic.Int32
	var failures sync.Map
	fail := func(key string, err error) { failures.Store(key, err) }
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			owner := Owner{Hostname: "host", PID: 100 + w, Alive: live}
			for i := 0; i < rounds; i++ {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				l, err := AcquirePresence(ctx, root, locks, OpCheckpoint, owner)
				cancel()
				if err != nil {
					fail("writer acquire", err)
					return
				}
				writing.Add(1)
				if collecting.Load() != 0 {
					fail("overlap", errors.New("a writer entered while a collector held exclusive access"))
				}
				writing.Add(-1)
				if err := l.Release(); err != nil {
					fail("writer release", err)
					return
				}
			}
		}(w)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		owner := Owner{Hostname: "host", PID: 99, Alive: live}
		for i := 0; i < rounds; i++ {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			l, err := AcquireCollectorExclusive(ctx, root, locks, OpDoctorRepair, owner)
			cancel()
			if err != nil {
				fail("collector acquire", err)
				return
			}
			collecting.Add(1)
			if writing.Load() != 0 {
				fail("overlap", errors.New("a collector entered while a writer was protected"))
			}
			collecting.Add(-1)
			if err := l.Release(); err != nil {
				fail("collector release", err)
				return
			}
		}
	}()
	wg.Wait()
	failures.Range(func(k, v any) bool {
		t.Errorf("%s: %v", k, v)
		return true
	})
	if left := dirNames(t, stagingDirFor(root)); len(left) != 0 {
		t.Fatalf("staging left behind: %v", left)
	}
}
