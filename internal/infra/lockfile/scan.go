package lockfile

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	"awarer/internal/infra/fsx"
)

// maxLockFileSize bounds how much of a lock file the scanner reads. A recognized
// lock record is tiny; anything larger is not one of ours, so an oversized file is
// rejected (and classified unknown) rather than parsed from a truncated prefix —
// which could otherwise accept valid JSON in the first bytes and silently drop
// trailing garbage.
const maxLockFileSize = 64 * 1024

// EntryState is how the scanner classified one file in the locks directory.
type EntryState int

const (
	// EntryActive: a recognized record whose owner appears live.
	EntryActive EntryState = iota + 1
	// EntryStale: a recognized record provably safe to remove.
	EntryStale
	// EntryUnknown: a file the scanner could not recognize as a lock record (a
	// directory, an unreadable file, an unsupported schema, or malformed JSON). It
	// is never a removal target — discarding it could drop a live writer's
	// protection.
	EntryUnknown
)

func (s EntryState) String() string {
	switch s {
	case EntryActive:
		return "active"
	case EntryStale:
		return "stale"
	case EntryUnknown:
		return "unknown"
	default:
		return "invalid"
	}
}

// ScanEntry is one classified file under .awa/locks. Record is meaningful only when
// State is EntryActive or EntryStale; Detail explains an EntryUnknown.
type ScanEntry struct {
	Name   string
	Path   string
	State  EntryState
	Record Record
	Detail string
}

// ScanDir lists locksDir under the project root no-follow and classifies every
// entry as active, stale, or unknown, using the same parse-and-classify path doctor
// and GC rely on. An absent locks directory is a clean (nil, nil) result. A
// symlinked or unreadable locks directory is returned as an error for the caller to
// interpret (doctor reports that through its layout check). now/staleAfter/hostname/
// alive are injected so classification is testable without real time or processes.
func ScanDir(root, locksDir string, now time.Time, staleAfter time.Duration, hostname string, alive func(pid int) bool) ([]ScanEntry, error) {
	return scanDir(root, locksDir, now, staleAfter, hostname, alive, scanHooks{})
}

// scanHooks lets a test act between the steps of one scan, where a concurrent writer
// would: after the listing, and after one entry's bytes have been read.
type scanHooks struct {
	listed func()
	read   func(name string)
}

func scanDir(root, locksDir string, now time.Time, staleAfter time.Duration, hostname string, alive func(pid int) bool, hooks scanHooks) ([]ScanEntry, error) {
	relDir, err := fsx.RelUnder(root, locksDir)
	if err != nil {
		return nil, err
	}
	entries, err := fsx.ReadDirNoFollow(root, relDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	// Directory reads are not ordered; sort by name so callers (doctor findings, gc
	// candidates) see a deterministic, stable listing.
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	if hooks.listed != nil {
		hooks.listed()
	}
	out := make([]ScanEntry, 0, len(entries))
	for _, e := range entries {
		p := filepath.Join(locksDir, e.Name())
		se := ScanEntry{Name: e.Name(), Path: p, State: EntryUnknown}
		if e.Name() == StagingDirName && e.IsDir() {
			// The lock-local staging directory, listed no-follow as a real directory: it
			// holds unpublished token bytes, which protect nothing. Anything else carrying
			// its name falls through and is classified like every other entry.
			continue
		}
		if e.IsDir() {
			se.Detail = "unrecognized lock entry (a directory)"
			out = append(out, se)
			continue
		}
		data, err := readLockFile(root, locksDir, e.Name())
		if err != nil {
			if errors.Is(err, fsx.ErrDeletePending) || errors.Is(err, os.ErrNotExist) && leafReleased(root, relDir, e.Name()) {
				continue
			}
			se.Detail = "cannot read lock file: " + err.Error()
			out = append(out, se)
			continue
		}
		if hooks.read != nil {
			hooks.read(e.Name())
		}
		rec, err := Parse(data)
		if err != nil {
			// A publisher's temporary file is read empty or partial while it is being
			// written, and it is gone once the token it carried is linked into place. A
			// leaf that is confirmed missing protects nothing, so it is not an unknown
			// lock; one that is still there is, whatever its name.
			if leafReleased(root, relDir, e.Name()) {
				continue
			}
			se.Detail = "unrecognized lock record: " + err.Error()
			out = append(out, se)
			continue
		}
		se.Record = rec
		switch rec.Classify(now, staleAfter, hostname, alive) {
		case StatusStale:
			se.State = EntryStale
		default:
			se.State = EntryActive
		}
		out = append(out, se)
	}
	return out, nil
}

// A writer releasing between the listing and the read is ordinary, and calling it
// unknown protection makes a collector refuse the moment the writer it waited for
// finishes. The same holds for a publisher's temporary file that is read before its
// bytes arrive and removed once the token it carried is in place, and for a leaf the
// read found delete-pending: its owner's removal is already completing. A not-exist that cannot be pinned on the leaf — the directory itself is
// missing or unreachable — stays unknown, because the record may still be there unread.
func leafReleased(root, relDir, name string) bool {
	dir, err := fsx.OpenDirNoFollow(root, relDir)
	if err != nil {
		return false
	}
	defer func() { _ = dir.Close() }()
	_, _, err = fsx.LstatAt(dir, name)
	return errors.Is(err, os.ErrNotExist)
}

// readLockFile reads one lock file no-follow, capped at maxLockFileSize so an
// oversized file is rejected rather than parsed from a truncated prefix. The read
// tolerates the token's removal: every token's owner unlinks it on release, and a
// scanner holding it open must neither make that release fail nor read the owner's
// in-progress removal as an unreadable lock.
func readLockFile(root, locksDir, name string) ([]byte, error) {
	rel, err := fsx.RelUnder(root, filepath.Join(locksDir, name))
	if err != nil {
		return nil, err
	}
	f, err := fsx.OpenRemovableNoFollowAt(root, rel)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	// Read one byte past the cap to detect an oversized file without loading it whole.
	data, err := io.ReadAll(io.LimitReader(f, maxLockFileSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxLockFileSize {
		return nil, errors.New("lock file is too large to be a lock record")
	}
	return data, nil
}
