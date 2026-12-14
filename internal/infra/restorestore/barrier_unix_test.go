//go:build darwin || linux || freebsd

package restorestore

import (
	"errors"
	"io/fs"
	"os"
	"testing"

	"awarer/internal/domain/paths"
	"awarer/internal/infra/fsx"
)

// TestPublishDestinationBarrierFailureReportsAFailedRollback: when the rollback after a
// failed destination barrier cannot itself complete, the error carries both causes; the
// caller is never told the cleanup succeeded. The hook makes the restores directory
// unwritable, so removing the record's own entry there is refused.
func TestPublishDestinationBarrierFailureReportsAFailedRollback(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory write permission; the rollback cannot be made to fail")
	}
	h := setup(t)
	id := h.id(1)
	restores := h.layout.RestoresDir()
	t.Cleanup(func() { _ = os.Chmod(restores, paths.DirPerm) })
	calls := h.failBarrier(t, syncPublished, func(dir *os.File) {
		if _, _, err := fsx.LstatAt(dir, id.String()); err != nil {
			t.Fatalf("destination barrier ran before the record was renamed into place: %v", err)
		}
		if err := os.Chmod(restores, 0o500); err != nil {
			t.Fatal(err)
		}
	})
	rec, err := h.publishFixture(id)
	if !errors.Is(err, errBarrier) {
		t.Fatalf("Publish err = %v, want the destination barrier failure", err)
	}
	if !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("Publish err = %v, want it to report the refused rollback too", err)
	}
	if *calls != 1 {
		t.Fatalf("destination barrier ran %d times, want 1", *calls)
	}
	if !rec.ID().IsZero() {
		t.Fatalf("a failed barrier returned recovery observation %s", rec.ID())
	}
}
