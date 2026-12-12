package cli

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"awarer/internal/app/lockrelease"
	"awarer/internal/domain/config"
	"awarer/internal/domain/hashing"
	"awarer/internal/domain/paths"
	"awarer/internal/domain/worktree"
	"awarer/internal/infra/blake3hash"
	"awarer/internal/infra/lockfile"
	"awarer/internal/infra/sqliteindex"
)

// garbageIndexBytes stands in for a damaged index: SQLite reads it and reports
// SQLITE_NOTADB.
var garbageIndexBytes = bytes.Repeat([]byte("garbage index page "), 400)

// lockJournal records lease transitions across the lockers of one test, so ordering
// is asserted from the sequence that actually happened, not inferred from timing.
type lockJournal struct {
	mu     sync.Mutex
	events []string
}

func (j *lockJournal) add(e string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.events = append(j.events, e)
}

func (j *lockJournal) snapshot() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return slices.Clone(j.events)
}

// journaledLocker wraps a real locker. before runs ahead of each acquisition and
// after once it succeeded (the seams a test uses to stage a peer's action at an
// exact point); releaseErr, when set, makes the n-th release report a failure after
// the real lease is released, so no lock is left behind.
type journaledLocker struct {
	name       string
	inner      lockAcquirer
	journal    *lockJournal
	before     func()
	after      func()
	releaseErr func(n int) error
	releases   *int
}

func (l journaledLocker) Acquire() (func() error, error) {
	if l.before != nil {
		l.before()
	}
	release, err := l.inner.Acquire()
	if err != nil {
		l.journal.add(l.name + " acquire failed")
		return nil, err
	}
	l.journal.add(l.name + " acquired")
	if l.after != nil {
		l.after()
	}
	return func() error {
		err := release()
		l.journal.add(l.name + " released")
		if l.releases != nil {
			*l.releases++
			if l.releaseErr != nil && err == nil {
				err = l.releaseErr(*l.releases)
			}
		}
		return err
	}, nil
}

// failingLocker is a collector acquisition that gives up with err, as a configured
// wait running out or an interruption does.
type failingLocker struct{ err error }

func (f failingLocker) Acquire() (func() error, error) { return nil, f.err }

type indexLockFixture struct {
	layout   paths.Layout
	journal  *lockJournal
	index    *writerIndex
	notices  []string
	presence journaledLocker
	collect  journaledLocker
}

func newIndexLockFixture(t *testing.T, timeout time.Duration) *indexLockFixture {
	t.Helper()
	layout := paths.New(t.TempDir())
	if err := os.MkdirAll(layout.IndexesDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	f := &indexLockFixture{layout: layout, journal: &lockJournal{}, index: &writerIndex{dir: layout.IndexesDir()}}
	ctx := context.Background()
	f.presence = journaledLocker{name: "presence", journal: f.journal, inner: newPresenceLocker(ctx, layout, lockfile.OpCheckpoint, timeout)}
	f.collect = journaledLocker{name: "collector", journal: f.journal, inner: newCollectorLocker(ctx, layout, lockfile.OpCheckpoint, timeout)}
	t.Cleanup(func() { _ = f.index.Close() })
	return f
}

func (f *indexLockFixture) locker() indexedPresenceLocker {
	return indexedPresenceLocker{
		presence:  f.presence,
		collector: f.collect,
		layout:    f.layout,
		index:     f.index,
		notify:    func(s string) { f.notices = append(f.notices, s) },
	}
}

func (f *indexLockFixture) dbPath() string {
	return filepath.Join(f.layout.IndexesDir(), sqliteindex.FileName)
}

func (f *indexLockFixture) writeGarbage(t *testing.T) {
	t.Helper()
	for _, name := range sqliteindex.OwnedFiles() {
		if err := os.WriteFile(filepath.Join(f.layout.IndexesDir(), name), garbageIndexBytes, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// ownedState captures the owned files that exist and their bytes, for "nothing was
// created, changed or removed" assertions.
func (f *indexLockFixture) ownedState(t *testing.T) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	for _, name := range sqliteindex.OwnedFiles() {
		b, err := os.ReadFile(filepath.Join(f.layout.IndexesDir(), name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		out[name] = b
	}
	return out
}

func assertSameOwnedState(t *testing.T, got, want map[string][]byte) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("owned index files: got %d, want %d", len(got), len(want))
	}
	for name, b := range want {
		if !bytes.Equal(got[name], b) {
			t.Errorf("%s changed", name)
		}
	}
}

// assertDatabaseKept checks the non-recovery contract after a mutable open has run:
// the database keeps its bytes. SQLite's own WAL lifecycle may still drop sidecars
// it judged invalid while closing the failed connection; that is SQLite's handling,
// not an awa removal, and is deliberately not asserted against.
func assertDatabaseKept(t *testing.T, got, want map[string][]byte) {
	t.Helper()
	b, ok := got[sqliteindex.FileName]
	if !ok || !bytes.Equal(b, want[sqliteindex.FileName]) {
		t.Fatalf("%s was removed or changed", sqliteindex.FileName)
	}
}

func assertJournal(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("lock sequence:\n got  %q\n want %q", got, want)
	}
}

// writeMarkedIndex builds a healthy index holding one committed row for marker, as a
// peer writer that had already repaired the index would leave it.
func writeMarkedIndex(t *testing.T, dir, marker string) {
	t.Helper()
	for _, name := range sqliteindex.OwnedFiles() {
		_ = os.Remove(filepath.Join(dir, name))
	}
	idx, err := sqliteindex.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()
	ctx := context.Background()
	tx, err := idx.BeginScan(ctx, testScanMeta(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Upsert(ctx, testEntry(t, marker)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx, blake3hash.New().HashBytes([]byte("tree")), time.Unix(2, 0)); err != nil {
		t.Fatal(err)
	}
}

type zeroBytes struct{}

func (zeroBytes) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func testScanMeta(t *testing.T) worktree.ScanMetadata {
	t.Helper()
	id, err := worktree.NewScanID(1000, zeroBytes{})
	if err != nil {
		t.Fatal(err)
	}
	ch, err := hashing.ParseConfigHash("blake3:" + strings.Repeat("0", 62) + "ab")
	if err != nil {
		t.Fatal(err)
	}
	root := "/tmp/proj"
	if runtime.GOOS == "windows" {
		root = `C:\proj`
	}
	return worktree.ScanMetadata{ScanID: id, Root: root, ConfigHash: ch, TrustMode: config.TrustNormal, StartedAt: time.Unix(0, 1000)}
}

func testEntry(t *testing.T, path string) worktree.Entry {
	t.Helper()
	rel, err := worktree.ParseRelPath(path)
	if err != nil {
		t.Fatal(err)
	}
	content, err := blake3hash.New().HashReader(strings.NewReader(path))
	if err != nil {
		t.Fatal(err)
	}
	return worktree.Entry{
		Path:    rel,
		Kind:    worktree.KindRegular,
		Content: content,
		Storage: worktree.StorageBlob,
		Stat:    worktree.StatSignature{Size: 10, MtimeNs: 100, CtimeNs: 200, Mode: 0o644, Dev: 1, Ino: 2, Nlink: 1},
	}
}

func TestIndexedLockHealthyIndexUsesPresenceOnly(t *testing.T) {
	f := newIndexLockFixture(t, 5*time.Second)
	release, err := f.locker().Acquire()
	if err != nil {
		t.Fatal(err)
	}
	if f.index.idx == nil {
		t.Fatal("index not open under the acquired lock")
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if f.index.idx != nil {
		t.Fatal("index still open after the lock was released")
	}
	assertJournal(t, f.journal.snapshot(), "presence acquired", "presence released")
	if len(f.notices) != 0 {
		t.Fatalf("unexpected notice: %q", f.notices)
	}
}

// TestIndexedLockRecoversCorruptIndexUnderCollector is the ordering witness: the
// writer leaves presence before waiting for collector exclusion, discards the
// corrupt group only under it, and is back under presence with a fresh index.
func TestIndexedLockRecoversCorruptIndexUnderCollector(t *testing.T) {
	f := newIndexLockFixture(t, 5*time.Second)
	f.writeGarbage(t)
	// The real collector acquisition drains active writers with a short wait: had
	// this writer kept its presence, the drain could not finish and Acquire would
	// time out instead of recovering.
	f.collect.inner = newCollectorLocker(context.Background(), f.layout, lockfile.OpCheckpoint, 500*time.Millisecond)
	release, err := f.locker().Acquire()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tx, err := f.index.BeginScan(ctx, testScanMeta(t))
	if err != nil {
		t.Fatalf("recovered index not writable: %v", err)
	}
	_ = tx.Rollback()
	if err := release(); err != nil {
		t.Fatal(err)
	}
	assertJournal(t, f.journal.snapshot(),
		"presence acquired", "presence released",
		"collector acquired", "collector released",
		"presence acquired", "presence released")
	if len(f.notices) != 1 || !strings.Contains(f.notices[0], "corrupt") {
		t.Fatalf("notices = %q, want one recovery notice", f.notices)
	}
	if err := sqliteindex.Inspect(f.layout.IndexesDir(), true); err != nil {
		t.Fatalf("index after recovery: %v", err)
	}
}

// TestIndexedLockKeepsPeerReplacement stages a peer writer's repair between this
// writer's stale diagnosis and its re-diagnosis under exclusion: the healthy
// replacement survives with its row, and nothing is reported as discarded.
func TestIndexedLockKeepsPeerReplacement(t *testing.T) {
	f := newIndexLockFixture(t, 5*time.Second)
	f.writeGarbage(t)
	f.collect.before = func() { writeMarkedIndex(t, f.layout.IndexesDir(), "peer") }

	release, err := f.locker().Acquire()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = release() }()
	_, ok, err := f.index.Lookup(context.Background(), testEntry(t, "peer").Path)
	if err != nil || !ok {
		t.Fatalf("peer's replacement lost: found=%v err=%v", ok, err)
	}
	if len(f.notices) != 0 {
		t.Fatalf("notices = %q; a kept replacement is not a rebuild", f.notices)
	}
}

// TestIndexedLockRefusesPeerNewerReplacement: a newer awa's index found under
// exclusion is refused, left untouched, and presence is not reacquired.
func TestIndexedLockRefusesPeerNewerReplacement(t *testing.T) {
	f := newIndexLockFixture(t, 5*time.Second)
	f.writeGarbage(t)
	var newer map[string][]byte
	f.collect.before = func() {
		writeMarkedIndex(t, f.layout.IndexesDir(), "newer")
		raw, err := sql.Open("sqlite", "file:"+f.dbPath())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := raw.Exec("CREATE TABLE newer_feature (x INTEGER); UPDATE schema_meta SET version = 999;"); err != nil {
			t.Fatal(err)
		}
		_ = raw.Close()
		newer = f.ownedState(t)
	}

	_, err := f.locker().Acquire()
	if !errors.Is(err, sqliteindex.ErrSchemaTooNew) || !errors.Is(err, errWorktreeIndexOpen) {
		t.Fatalf("Acquire = %v, want a tagged ErrSchemaTooNew", err)
	}
	if got := f.ownedState(t); !bytes.Equal(got[sqliteindex.FileName], newer[sqliteindex.FileName]) {
		t.Fatal("newer index changed")
	}
	assertJournal(t, f.journal.snapshot(),
		"presence acquired", "presence released",
		"collector acquired", "collector released")
}

// TestIndexedLockCollectorFailureStops covers the collector wait ending (deadline or
// interruption): the cause is kept, the files are untouched, and presence is not
// reacquired.
func TestIndexedLockCollectorFailureStops(t *testing.T) {
	for _, cause := range []error{
		fmt.Errorf("lockfile: waiting for gc.lock: %w", lockfile.ErrLockTimeout),
		fmt.Errorf("lockfile: waiting for gc.lock: %w", context.Canceled),
	} {
		t.Run(cause.Error(), func(t *testing.T) {
			f := newIndexLockFixture(t, 5*time.Second)
			f.writeGarbage(t)
			before := f.ownedState(t)
			f.collect.inner = failingLocker{err: cause}

			_, err := f.locker().Acquire()
			if !errors.Is(err, errors.Unwrap(cause)) {
				t.Fatalf("Acquire = %v, want cause %v", err, errors.Unwrap(cause))
			}
			assertDatabaseKept(t, f.ownedState(t), before)
			assertJournal(t, f.journal.snapshot(), "presence acquired", "presence released", "collector acquire failed")
		})
	}
}

// TestIndexedLockFailedPresenceReleaseStops: a presence release that fails gives no
// permission to wait for exclusion; the collector is never requested.
func TestIndexedLockFailedPresenceReleaseStops(t *testing.T) {
	f := newIndexLockFixture(t, 5*time.Second)
	f.writeGarbage(t)
	before := f.ownedState(t)
	n := 0
	f.presence.releases = &n
	f.presence.releaseErr = func(int) error { return errors.New("token busy") }

	_, err := f.locker().Acquire()
	released, primary := lockrelease.Split(err)
	if len(released) != 1 || !errors.Is(primary, sqliteindex.ErrCorrupt) {
		t.Fatalf("Acquire = %v, want the corrupt open beside one release failure", err)
	}
	assertDatabaseKept(t, f.ownedState(t), before)
	assertJournal(t, f.journal.snapshot(), "presence acquired", "presence released")
}

// TestIndexedLockFailedCollectorReleaseStops: a collector release that fails after a
// successful repair still ends the acquisition; presence is not reacquired.
func TestIndexedLockFailedCollectorReleaseStops(t *testing.T) {
	f := newIndexLockFixture(t, 5*time.Second)
	f.writeGarbage(t)
	n := 0
	f.collect.releases = &n
	f.collect.releaseErr = func(int) error { return errors.New("collector busy") }

	_, err := f.locker().Acquire()
	if released, _ := lockrelease.Split(err); len(released) != 1 {
		t.Fatalf("Acquire = %v, want a collector release failure", err)
	}
	assertJournal(t, f.journal.snapshot(),
		"presence acquired", "presence released",
		"collector acquired", "collector released")
	if len(f.notices) != 0 {
		t.Fatalf("notices = %q; the command did not proceed", f.notices)
	}
}

// TestIndexedLockAllowsOneRecoveryCycle: corruption that reappears after the cycle is
// returned, not repaired again.
func TestIndexedLockAllowsOneRecoveryCycle(t *testing.T) {
	f := newIndexLockFixture(t, 5*time.Second)
	f.writeGarbage(t)
	n := 0
	f.collect.releases = &n
	f.collect.releaseErr = func(int) error {
		f.writeGarbage(t) // corrupted again before the fresh open
		return nil
	}

	_, err := f.locker().Acquire()
	if !errors.Is(err, sqliteindex.ErrCorrupt) || !errors.Is(err, errWorktreeIndexOpen) {
		t.Fatalf("Acquire = %v, want a tagged ErrCorrupt", err)
	}
	assertJournal(t, f.journal.snapshot(),
		"presence acquired", "presence released",
		"collector acquired", "collector released",
		"presence acquired", "presence released")
	if f.index.idx != nil {
		t.Fatal("index left open after the failed acquisition")
	}
}

// TestIndexedLockNonCorruptFailureDoesNotRecover: an open refused for any other
// reason (here a newer schema) keeps its refusal and never escalates to exclusion.
func TestIndexedLockNonCorruptFailureDoesNotRecover(t *testing.T) {
	f := newIndexLockFixture(t, 5*time.Second)
	writeMarkedIndex(t, f.layout.IndexesDir(), "x")
	raw, err := sql.Open("sqlite", "file:"+f.dbPath())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec("UPDATE schema_meta SET version = 999"); err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()
	before := f.ownedState(t)

	_, err = f.locker().Acquire()
	if !errors.Is(err, sqliteindex.ErrSchemaTooNew) || !errors.Is(err, errWorktreeIndexOpen) {
		t.Fatalf("Acquire = %v, want a tagged ErrSchemaTooNew", err)
	}
	if !bytes.Equal(f.ownedState(t)[sqliteindex.FileName], before[sqliteindex.FileName]) {
		t.Fatal("refused index changed")
	}
	assertJournal(t, f.journal.snapshot(), "presence acquired", "presence released")
}

// TestIndexedLockHeldCollectorLeavesIndexUntouched holds a real collector lease, as
// gc or doctor --repair would: the writer times out waiting for presence without
// creating or repairing any index file, absent or corrupt, and succeeds after release.
func TestIndexedLockHeldCollectorLeavesIndexUntouched(t *testing.T) {
	for _, corrupt := range []bool{false, true} {
		t.Run(fmt.Sprintf("corrupt=%v", corrupt), func(t *testing.T) {
			f := newIndexLockFixture(t, 50*time.Millisecond)
			if corrupt {
				f.writeGarbage(t)
			}
			before := f.ownedState(t)
			held, err := lockfile.AcquireCollectorExclusive(context.Background(), f.layout.Root(), f.layout.LocksDir(), lockfile.OpGC, lockfile.Owner{})
			if err != nil {
				t.Fatal(err)
			}

			_, err = f.locker().Acquire()
			if !errors.Is(err, lockfile.ErrLockTimeout) {
				t.Fatalf("Acquire under a held collector = %v, want ErrLockTimeout", err)
			}
			assertSameOwnedState(t, f.ownedState(t), before)
			assertJournal(t, f.journal.snapshot(), "presence acquire failed")

			if err := held.Release(); err != nil {
				t.Fatal(err)
			}
			release, err := f.locker().Acquire()
			if err != nil {
				t.Fatalf("Acquire after the collector released: %v", err)
			}
			if err := release(); err != nil {
				t.Fatal(err)
			}
			if err := sqliteindex.Inspect(f.layout.IndexesDir(), true); err != nil {
				t.Fatalf("index after use: %v", err)
			}
		})
	}
}

// TestIndexedLockHeldCollectorInterruption: cancelling the root context while the
// writer waits out a held collector reports the interruption, not a timeout, and
// leaves the corrupt index as it was.
func TestIndexedLockHeldCollectorInterruption(t *testing.T) {
	f := newIndexLockFixture(t, time.Minute)
	f.writeGarbage(t)
	before := f.ownedState(t)
	held, err := lockfile.AcquireCollectorExclusive(context.Background(), f.layout.Root(), f.layout.LocksDir(), lockfile.OpGC, lockfile.Owner{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Release() }()
	ctx, cancel := context.WithCancel(context.Background())
	f.presence.inner = newPresenceLocker(ctx, f.layout, lockfile.OpCheckpoint, time.Minute)
	f.presence.before = cancel

	_, err = f.locker().Acquire()
	if !errors.Is(err, context.Canceled) || errors.Is(err, lockfile.ErrLockTimeout) {
		t.Fatalf("Acquire = %v, want an interruption", err)
	}
	assertSameOwnedState(t, f.ownedState(t), before)
}

// TestIndexedLockConcurrentCorruptOpeners runs two writers that both diagnose the
// same corrupt index. Neither waits for exclusion while holding presence (if one did,
// the other's drain could never finish and both would time out), exactly one
// discards the file, and the other keeps that writer's replacement.
func TestIndexedLockConcurrentCorruptOpeners(t *testing.T) {
	layout := paths.New(t.TempDir())
	if err := os.MkdirAll(layout.IndexesDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	journal := &lockJournal{}
	var bothLeft sync.WaitGroup
	bothLeft.Add(2)
	var mu sync.Mutex
	var notices []string

	newWriter := func(name string) (indexedPresenceLocker, *writerIndex) {
		ctx := context.Background()
		idx := &writerIndex{dir: layout.IndexesDir()}
		t.Cleanup(func() { _ = idx.Close() })
		collect := journaledLocker{
			name: name + " collector", journal: journal,
			inner: newCollectorLocker(ctx, layout, lockfile.OpCheckpoint, 10*time.Second),
			// Both writers have given up presence before either asks for exclusion.
			before: func() { bothLeft.Done(); bothLeft.Wait() },
		}
		return indexedPresenceLocker{
			presence:  journaledLocker{name: name + " presence", journal: journal, inner: newPresenceLocker(ctx, layout, lockfile.OpCheckpoint, 10*time.Second)},
			collector: collect,
			layout:    layout,
			index:     idx,
			notify: func(s string) {
				mu.Lock()
				defer mu.Unlock()
				notices = append(notices, name)
			},
		}, idx
	}
	for _, n := range sqliteindex.OwnedFiles() {
		if err := os.WriteFile(filepath.Join(layout.IndexesDir(), n), garbageIndexBytes, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, name := range []string{"a", "b"} {
		locker, idx := newWriter(name)
		wg.Add(1)
		go func() {
			defer wg.Done()
			release, err := locker.Acquire()
			if err != nil {
				errs[i] = err
				return
			}
			if _, _, err := idx.Lookup(context.Background(), testEntry(t, "x").Path); err != nil {
				errs[i] = err
			}
			errs[i] = errors.Join(errs[i], release())
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("writer %d: %v", i, err)
		}
	}
	if len(notices) != 1 {
		t.Fatalf("discarding writers = %q, want exactly one", notices)
	}
	if err := sqliteindex.Inspect(layout.IndexesDir(), true); err != nil {
		t.Fatalf("index after both writers: %v", err)
	}
	events := journal.snapshot()
	for _, w := range []string{"a", "b"} {
		released := slices.Index(events, w+" presence released")
		collector := slices.Index(events, w+" collector acquired")
		if released < 0 || collector < 0 || released > collector {
			t.Fatalf("writer %s did not leave presence before exclusion: %q", w, events)
		}
	}
}
