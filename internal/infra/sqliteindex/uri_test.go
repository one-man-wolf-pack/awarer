package sqliteindex

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	sqlitedriver "modernc.org/sqlite"
	sqlitelib "modernc.org/sqlite/lib"
)

// TestConnectionStringsAddressNativePath pins the native-path to file: URI
// conversion both connection strings share. A Windows drive path must become an
// absolute URI path with an empty authority (a drive letter parsed as a host is
// rejected by SQLite), while a Unix backslash is an ordinary filename byte that
// must stay escaped rather than become a separator. Filename metacharacters are
// escaped so they never turn into a query or fragment, and each mode's options
// form the single query exactly once.
func TestConnectionStringsAddressNativePath(t *testing.T) {
	var dbPath, wantPath string
	if runtime.GOOS == "windows" {
		dbPath = `C:\a b\#100%\ü\worktree.sqlite`
		wantPath = "file:///C:/a%20b/%23100%25/%C3%BC/worktree.sqlite"
	} else {
		dbPath = `/tmp/a\b #100%/ü/worktree.sqlite`
		wantPath = "file:///tmp/a%5Cb%20%23100%25/%C3%BC/worktree.sqlite"
	}
	for _, tc := range []struct {
		name, got, wantQuery string
	}{
		{"mutable", dsn(dbPath), "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)&_pragma=synchronous(NORMAL)"},
		{"read-only", readOnlyDSN(dbPath), "mode=ro&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)"},
	} {
		if want := wantPath + "?" + tc.wantQuery; tc.got != want {
			t.Errorf("%s connection string = %q, want %q", tc.name, tc.got, want)
		}
		if n := strings.Count(tc.got, "?"); n != 1 {
			t.Errorf("%s connection string has %d query separators, want 1: %q", tc.name, n, tc.got)
		}
	}
}

// TestReadOnlyConnectionReadsButRefusesWrites proves, on a path that needs URI
// escaping, that the read-only connection string opens the intended existing
// database (it reads the committed schema stamp) and that SQLite itself refuses a
// write through it with SQLITE_READONLY, leaving the database bytes unchanged. The
// successful read first distinguishes no-write behavior from an inability to open.
func TestReadOnlyConnectionReadsButRefusesWrites(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "space #100% ü путь")
	idx, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := idx.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	dbPath := filepath.Join(dir, FileName)
	before, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("ReadFile db: %v", err)
	}

	db, err := sql.Open("sqlite", readOnlyDSN(dbPath))
	if err != nil {
		t.Fatalf("sql.Open read-only: %v", err)
	}
	db.SetMaxOpenConns(1)
	var version int
	if err := db.QueryRow("SELECT version FROM schema_meta WHERE id = 1").Scan(&version); err != nil {
		_ = db.Close()
		t.Fatalf("read schema stamp through read-only connection: %v", err)
	}
	if version != 1 {
		t.Errorf("schema stamp = %d, want 1 (the database Open created)", version)
	}
	_, werr := db.Exec("CREATE TABLE stray (x INTEGER)")
	if err := db.Close(); err != nil {
		t.Fatalf("Close read-only: %v", err)
	}
	var se *sqlitedriver.Error
	if !errors.As(werr, &se) || se.Code()&0xff != sqlitelib.SQLITE_READONLY {
		t.Fatalf("write through read-only connection = %v, want SQLITE_READONLY", werr)
	}

	after, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("ReadFile db: %v", err)
	}
	if string(before) != string(after) {
		t.Errorf("database bytes changed through the read-only connection")
	}
}
