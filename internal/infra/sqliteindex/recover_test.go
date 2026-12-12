package sqliteindex_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"awarer/internal/domain/paths"
	"awarer/internal/infra/sqliteindex"
)

// garbageIndex is a non-database payload of the size a real page would have, so the
// fixture is a file SQLite reads and rejects rather than a trivially short one.
var garbageIndex = bytes.Repeat([]byte("not a sqlite database "), 300)

// indexLayout returns a project layout whose indexes directory exists, so tests
// drive RecoverCorrupt through the same root-anchored path production uses.
func indexLayout(t *testing.T) paths.Layout {
	t.Helper()
	layout := paths.New(t.TempDir())
	if err := os.MkdirAll(layout.IndexesDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	return layout
}

// writeOwned writes content to every owned index file, so recovery is shown to
// remove the whole group, sidecars included.
func writeOwned(t *testing.T, dir string, content []byte) {
	t.Helper()
	for _, name := range sqliteindex.OwnedFiles() {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// snapshotOwned reads every owned file that exists, keyed by name, for "untouched"
// assertions that compare bytes, not just existence.
func snapshotOwned(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	for _, name := range sqliteindex.OwnedFiles() {
		b, err := os.ReadFile(filepath.Join(dir, name))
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

// assertOwnedUnchanged checks the non-removal contract: the database keeps its
// bytes and no owned file that existed is gone. SQLite may still create or touch WAL
// sidecars while opening read-only; that is not removal, and this is deliberately not
// a "no PRAGMA write" assertion.
func assertOwnedUnchanged(t *testing.T, dir string, before map[string][]byte) {
	t.Helper()
	after := snapshotOwned(t, dir)
	for name := range before {
		if _, ok := after[name]; !ok {
			t.Errorf("%s was removed", name)
		}
	}
	if !bytes.Equal(after[sqliteindex.FileName], before[sqliteindex.FileName]) {
		t.Errorf("%s changed", sqliteindex.FileName)
	}
}

func TestOpenClassifiesGarbageAsCorrupt(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, sqliteindex.FileName), garbageIndex, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := sqliteindex.Open(dir)
	if !errors.Is(err, sqliteindex.ErrCorrupt) {
		t.Fatalf("Open garbage = %v, want ErrCorrupt", err)
	}
	// The mutable open must not repair on its own: removal belongs to the protected
	// recovery path, never to whichever writer happened to open first.
	b, rerr := os.ReadFile(filepath.Join(dir, sqliteindex.FileName))
	if rerr != nil || !bytes.Equal(b, garbageIndex) {
		t.Fatalf("Open altered the corrupt index (err %v)", rerr)
	}
}

// TestOpenRefusesNewerSchemaWithDifferentShape is the mutable-open counterpart of
// TestInspectTooNewWinsOverShape: a newer version whose shape also differs is still a
// newer awa's index, refused without a downgrading rebuild.
func TestOpenRefusesNewerSchemaWithDifferentShape(t *testing.T) {
	dir := t.TempDir()
	idx := openIndex(t, dir)
	_ = idx.Close()

	dbPath := filepath.Join(dir, sqliteindex.FileName)
	raw, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`CREATE TABLE newer_feature (x INTEGER);
		UPDATE schema_meta SET version = 999;
		PRAGMA wal_checkpoint(TRUNCATE);`); err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()
	before := snapshotOwned(t, dir)

	if _, err := sqliteindex.Open(dir); !errors.Is(err, sqliteindex.ErrSchemaTooNew) {
		t.Fatalf("Open newer differing shape = %v, want ErrSchemaTooNew", err)
	}
	if !bytes.Equal(snapshotOwned(t, dir)[sqliteindex.FileName], before[sqliteindex.FileName]) {
		t.Fatal("Open rewrote a newer awa's index")
	}
	if err := sqliteindex.Inspect(dir, false); !errors.Is(err, sqliteindex.ErrSchemaTooNew) {
		t.Fatalf("after refused Open, Inspect = %v, want ErrSchemaTooNew (not downgraded)", err)
	}
}

func TestRecoverCorruptDiscardsOwnedGroupAndOpenRebuilds(t *testing.T) {
	ctx := context.Background()
	layout := indexLayout(t)
	dir := layout.IndexesDir()
	writeOwned(t, dir, garbageIndex)
	// A neighbour that is not part of the owned group must survive: recovery never
	// clears the indexes directory.
	neighbour := filepath.Join(dir, "unrelated.txt")
	if err := os.WriteFile(neighbour, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	discarded, err := sqliteindex.RecoverCorrupt(layout)
	if err != nil || !discarded {
		t.Fatalf("RecoverCorrupt = (%v, %v), want (true, nil)", discarded, err)
	}
	if got := snapshotOwned(t, dir); len(got) != 0 {
		t.Fatalf("owned files left after recovery: %d", len(got))
	}
	if _, err := os.Stat(neighbour); err != nil {
		t.Fatalf("recovery removed a non-owned file: %v", err)
	}

	idx := openIndex(t, dir)
	tx, err := idx.BeginScan(ctx, meta(t, 1000))
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Upsert(ctx, sampleEntry(t, "a.go")); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx, treeHash(t, "t"), time.Unix(2, 0)); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := idx.Lookup(ctx, relPath(t, "a.go")); err != nil || !ok {
		t.Fatalf("rebuilt index lookup = (%v, %v)", ok, err)
	}
}

// TestRecoverCorruptPreservesNonCorruptState covers every diagnosis under exclusion
// that does not authorize removal: the files are left byte-for-byte, and only the refusals report
// an error.
func TestRecoverCorruptPreservesNonCorruptState(t *testing.T) {
	cases := []struct {
		name    string
		prepare func(t *testing.T, dir string)
		wantErr error
	}{
		{name: "absent", prepare: func(*testing.T, string) {}},
		{name: "healthy", prepare: func(t *testing.T, dir string) {
			idx := openIndex(t, dir)
			_ = idx.Close()
		}},
		{name: "newer", wantErr: sqliteindex.ErrSchemaTooNew, prepare: func(t *testing.T, dir string) {
			idx := openIndex(t, dir)
			_ = idx.Close()
			stampVersion(t, dir, 999)
		}},
		{name: "newer with differing shape", wantErr: sqliteindex.ErrSchemaTooNew, prepare: func(t *testing.T, dir string) {
			idx := openIndex(t, dir)
			_ = idx.Close()
			raw, err := sql.Open("sqlite", "file:"+filepath.Join(dir, sqliteindex.FileName))
			if err != nil {
				t.Fatal(err)
			}
			defer raw.Close()
			if _, err := raw.Exec("CREATE TABLE newer_feature (x INTEGER); UPDATE schema_meta SET version = 999;"); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			layout := indexLayout(t)
			dir := layout.IndexesDir()
			tc.prepare(t, dir)
			before := snapshotOwned(t, dir)

			discarded, err := sqliteindex.RecoverCorrupt(layout)
			if discarded {
				t.Fatal("RecoverCorrupt discarded a non-corrupt index")
			}
			if tc.wantErr == nil && err != nil {
				t.Fatalf("RecoverCorrupt = %v, want nil", err)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("RecoverCorrupt = %v, want %v", err, tc.wantErr)
			}
			assertOwnedUnchanged(t, dir, before)
		})
	}
}

// TestRecoverCorruptDiscardsStaleIndexWithDamagedPages: a stray object makes the
// shape stale on the schema page while the data pages are damaged. Open's in-place
// rebuild fails with SQLITE_CORRUPT, yet the read-only diagnosis stops at "stale"
// before it reads a damaged page. Recovery must still discard it; otherwise every
// writer would stay blocked on an index nothing but doctor --repair could clear.
func TestRecoverCorruptDiscardsStaleIndexWithDamagedPages(t *testing.T) {
	layout := indexLayout(t)
	dir := layout.IndexesDir()
	idx := openIndex(t, dir)
	_ = idx.Close()
	dbPath := filepath.Join(dir, sqliteindex.FileName)
	raw, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	var pageSize int
	if err := raw.QueryRow("PRAGMA page_size").Scan(&pageSize); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec("CREATE TABLE stray (x INTEGER); INSERT INTO stray VALUES (1); PRAGMA wal_checkpoint(TRUNCATE);"); err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()
	b, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	for i := pageSize; i < len(b); i++ {
		b[i] = 0xA5 // damage every page after the schema page
	}
	if err := os.WriteFile(dbPath, b, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range sqliteindex.OwnedFiles()[1:] {
		_ = os.Remove(filepath.Join(dir, name))
	}

	if _, err := sqliteindex.Open(dir); !errors.Is(err, sqliteindex.ErrCorrupt) {
		t.Fatalf("Open = %v, want ErrCorrupt (the fixture must fail the in-place rebuild)", err)
	}
	if err := sqliteindex.Inspect(dir, true); !errors.Is(err, sqliteindex.ErrSchemaStale) {
		t.Fatalf("Inspect = %v, want ErrSchemaStale (the fixture must hide the damage from diagnosis)", err)
	}
	discarded, err := sqliteindex.RecoverCorrupt(layout)
	if err != nil || !discarded {
		t.Fatalf("RecoverCorrupt = (%v, %v), want (true, nil)", discarded, err)
	}
	reopened, err := sqliteindex.Open(dir)
	if err != nil {
		t.Fatalf("Open after recovery: %v", err)
	}
	_ = reopened.Close()
}

// TestRecoverCorruptRefusesUnsafeShapes proves a corrupt verdict is not enough when
// the owned group is not a set of plain files: a directory where a sidecar belongs is
// refused before anything — the corrupt database included — is removed.
func TestRecoverCorruptRefusesUnsafeShapes(t *testing.T) {
	layout := indexLayout(t)
	dir := layout.IndexesDir()
	if err := os.WriteFile(filepath.Join(dir, sqliteindex.FileName), garbageIndex, 0o600); err != nil {
		t.Fatal(err)
	}
	walDir := filepath.Join(dir, sqliteindex.FileName+"-wal")
	if err := os.Mkdir(walDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(walDir, "inner"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	discarded, err := sqliteindex.RecoverCorrupt(layout)
	if err == nil || discarded {
		t.Fatalf("RecoverCorrupt = (%v, %v), want refusal", discarded, err)
	}
	if b, rerr := os.ReadFile(filepath.Join(dir, sqliteindex.FileName)); rerr != nil || !bytes.Equal(b, garbageIndex) {
		t.Fatalf("refused recovery still touched the database (err %v)", rerr)
	}
	if _, err := os.Stat(filepath.Join(walDir, "inner")); err != nil {
		t.Fatalf("refused recovery touched the directory's contents: %v", err)
	}
}

func TestRecoverCorruptRefusesSymlinkedDatabase(t *testing.T) {
	layout := indexLayout(t)
	dir := layout.IndexesDir()
	target := filepath.Join(t.TempDir(), "outside.sqlite")
	if err := os.WriteFile(target, garbageIndex, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, sqliteindex.FileName)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	discarded, err := sqliteindex.RecoverCorrupt(layout)
	if err == nil || discarded {
		t.Fatalf("RecoverCorrupt = (%v, %v), want refusal", discarded, err)
	}
	if _, err := os.Lstat(filepath.Join(dir, sqliteindex.FileName)); err != nil {
		t.Fatalf("symlink removed: %v", err)
	}
	if b, err := os.ReadFile(target); err != nil || !bytes.Equal(b, garbageIndex) {
		t.Fatalf("symlink target changed (err %v)", err)
	}
}

func TestRecoverCorruptRefusesSymlinkedIndexesDir(t *testing.T) {
	layout := paths.New(t.TempDir())
	if err := os.MkdirAll(filepath.Dir(layout.IndexesDir()), 0o700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, sqliteindex.FileName), garbageIndex, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, layout.IndexesDir()); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	discarded, err := sqliteindex.RecoverCorrupt(layout)
	if err == nil || discarded {
		t.Fatalf("RecoverCorrupt = (%v, %v), want refusal", discarded, err)
	}
	if b, err := os.ReadFile(filepath.Join(outside, sqliteindex.FileName)); err != nil || !bytes.Equal(b, garbageIndex) {
		t.Fatalf("file behind the symlinked directory changed (err %v)", err)
	}
}

var errInjectedClose = errors.New("injected close failure")

// TestOpenCloseFailureIsNotRecoverable: when the failed mutable open cannot confirm
// its handle closed, the corruption verdict no longer authorizes recovery. Both causes
// stay in the error, which is unavailable rather than corrupt.
func TestOpenCloseFailureIsNotRecoverable(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, sqliteindex.FileName), garbageIndex, 0o600); err != nil {
		t.Fatal(err)
	}
	sqliteindex.FailCloseForTest(t, errInjectedClose)

	_, err := sqliteindex.Open(dir)
	switch {
	case errors.Is(err, sqliteindex.ErrCorrupt):
		t.Fatalf("Open = %v; an unconfirmed close must not keep the corruption verdict", err)
	case !errors.Is(err, sqliteindex.ErrUnavailable) || !errors.Is(err, errInjectedClose):
		t.Fatalf("Open = %v, want ErrUnavailable wrapping the close failure", err)
	case !strings.Contains(err.Error(), "not a database"):
		t.Fatalf("Open = %v, want the initiating corruption cause kept", err)
	}
}

// TestRecoverCorruptRefusesWhenDiagnosisCloseFails: a corrupt re-diagnosis whose
// handle did not close is not permission to remove the files.
func TestRecoverCorruptRefusesWhenDiagnosisCloseFails(t *testing.T) {
	layout := indexLayout(t)
	writeOwned(t, layout.IndexesDir(), garbageIndex)
	before := snapshotOwned(t, layout.IndexesDir())
	sqliteindex.FailCloseForTest(t, errInjectedClose)

	discarded, err := sqliteindex.RecoverCorrupt(layout)
	if discarded || errors.Is(err, sqliteindex.ErrCorrupt) || !errors.Is(err, errInjectedClose) || !strings.Contains(err.Error(), "not a database") {
		t.Fatalf("RecoverCorrupt = (%v, %v), want a refusal keeping the close failure and the verdict text", discarded, err)
	}
	if got := snapshotOwned(t, layout.IndexesDir()); len(got) != len(before) {
		t.Fatalf("files removed despite the unconfirmed close: had %d, now %d", len(before), len(got))
	}
}
