package sqliteindex

import (
	"database/sql"
	"testing"
)

// FailCloseForTest makes every handle close in this package report err after the
// real close, for the duration of t. Tests using it must not run in parallel.
func FailCloseForTest(t testing.TB, err error) {
	t.Helper()
	prev := closeDB
	closeDB = func(db *sql.DB) error {
		_ = db.Close()
		return err
	}
	t.Cleanup(func() { closeDB = prev })
}
