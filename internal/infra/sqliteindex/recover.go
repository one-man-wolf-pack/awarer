package sqliteindex

import (
	"errors"
	"fmt"
	"os"

	"awarer/internal/domain/paths"
	"awarer/internal/infra/fsx"
)

// RecoverCorrupt discards the worktree index files after a mutable Open reported
// ErrCorrupt, when the index is still diagnosed corrupt or stale. It reports whether
// it discarded them; the next Open then creates a fresh index that the following scan
// fills.
//
// The caller must hold collector exclusion (lockfile.AcquireCollectorExclusive), which
// drains and excludes every writer. Writer presence is not enough: peer writers may
// share it, and one of them may already have replaced the file this caller diagnosed.
// The diagnosis is therefore repeated here, under that exclusion. Only a strict
// ErrCorrupt or ErrSchemaStale verdict authorizes removal. Stale counts because the
// read-only diagnosis reports a non-current shape before it reaches damaged pages,
// and Open's in-place rebuild of exactly that shape is what failed. A peer's repair
// would leave the current shape, never a stale one.
//
//   - healthy or absent (a peer's replacement, or nothing there): nothing is removed;
//   - newer schema, unavailable, or any other failure: returned unchanged as a
//     refusal, with nothing removed.
//
// Removal is confined to the owned file group (OwnedFiles) in the indexes directory,
// which is opened without following links from the project root. A group member
// that exists as anything other than a regular file refuses the whole recovery
// before anything is removed. Each member is unlinked on its own, never
// recursively, and an absent member is not an error. A failed removal is returned
// as is; the caller treats it as a failed recovery, not a rebuilt index.
func RecoverCorrupt(layout paths.Layout) (bool, error) {
	// Inspect opens and closes its own read-only handle before returning, so no
	// connection of this process holds the files while they are removed.
	err := Inspect(layout.IndexesDir(), true)
	switch {
	case err == nil:
		return false, nil
	case !errors.Is(err, ErrCorrupt) && !errors.Is(err, ErrSchemaStale):
		return false, err
	}

	rel, err := fsx.RelUnder(layout.Root(), layout.IndexesDir())
	if err != nil {
		return false, fmt.Errorf("recovering worktree index: %w", err)
	}
	dir, err := fsx.OpenDirNoFollow(layout.Root(), rel)
	if err != nil {
		return false, fmt.Errorf("recovering worktree index: %w", err)
	}
	defer func() { _ = dir.Close() }()

	names := OwnedFiles()
	for _, name := range names {
		mode, _, err := fsx.LstatAt(dir, name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, fmt.Errorf("recovering worktree index: inspecting %s: %w", name, err)
		}
		if !mode.IsRegular() {
			return false, fmt.Errorf("recovering worktree index: %s is not a regular file (%s); refusing to remove it", name, mode.Type())
		}
	}
	for _, name := range names {
		if err := fsx.RemoveAt(dir, name); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, fmt.Errorf("recovering worktree index: removing %s: %w", name, err)
		}
	}
	return true, nil
}
