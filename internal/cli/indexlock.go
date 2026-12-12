package cli

import (
	"context"
	"errors"
	"fmt"

	"awarer/internal/app/lockrelease"
	"awarer/internal/domain/paths"
	"awarer/internal/domain/worktree"
	"awarer/internal/infra/sqliteindex"
)

// writerIndex is the mutable worktree index of one writer command (checkpoint, run).
// It is opened only by indexedPresenceLocker, under the lock that protects it, and
// never opens itself: opening the mutable index creates, migrates and may rebuild
// it, so a first use outside that protection would race a collector.
type writerIndex struct {
	dir string
	idx *sqliteindex.Index
	// closeErr is a failed close of the opened index, kept for the command to report
	// with its result: the close runs inside the lock release, whose own error is
	// reserved for the lock.
	closeErr error
}

// closeIndex closes an opened index. It is a variable only so tests can make the
// close fail; production always uses (*sqliteindex.Index).Close.
var closeIndex = (*sqliteindex.Index).Close

// errIndexNotOpen reports use of a writer index outside its protected window. The
// services take their lock before their first scan, so reaching it is a wiring bug.
var errIndexNotOpen = errors.New("worktree index used outside the writer lock")

// errWorktreeIndexOpen marks a failure to open or recover the mutable worktree index
// on a writer path, so checkpoint and run classify it with the storage exit code.
var errWorktreeIndexOpen = errors.New("opening worktree index")

func tagIndexOpen(err error) error { return fmt.Errorf("%w: %w", errWorktreeIndexOpen, err) }

func (w *writerIndex) open() error {
	idx, err := sqliteindex.Open(w.dir)
	if err != nil {
		return err
	}
	w.idx = idx
	return nil
}

// Close closes the index if it is open and records a failure for closeFailure. It
// is idempotent: once closed it returns nil.
func (w *writerIndex) Close() error {
	if w.idx == nil {
		return nil
	}
	err := closeIndex(w.idx)
	w.idx = nil
	if err != nil {
		err = fmt.Errorf("closing worktree index: %w", err)
		w.closeErr = errors.Join(w.closeErr, err)
	}
	return err
}

// closeFailure closes the index if it is still open and returns every close failure
// recorded so far, nil when all closes succeeded. The composition root joins it to
// the command's result, beside what the command already did.
func (w *writerIndex) closeFailure() error {
	_ = w.Close()
	return w.closeErr
}

// withIndexClose adds a failed index close to a writer command's result as the
// command's own failure. It is not a lock-release failure: the presence release was
// still attempted, and any failure of it stays a separate lockrelease entry in err.
func withIndexClose(err, closeErr error) error {
	if closeErr == nil {
		return err
	}
	return errors.Join(err, closeErr)
}

func (w *writerIndex) BeginScan(ctx context.Context, meta worktree.ScanMetadata) (worktree.ScanTx, error) {
	if w.idx == nil {
		return nil, errIndexNotOpen
	}
	return w.idx.BeginScan(ctx, meta)
}

func (w *writerIndex) Lookup(ctx context.Context, path worktree.RelPath) (worktree.IndexedEntry, bool, error) {
	if w.idx == nil {
		return worktree.IndexedEntry{}, false, errIndexNotOpen
	}
	return w.idx.Lookup(ctx, path)
}

func (w *writerIndex) Invalidate(ctx context.Context, path worktree.RelPath) error {
	if w.idx == nil {
		return errIndexNotOpen
	}
	return w.idx.Invalidate(ctx, path)
}

// lockAcquirer is the Acquire shape shared by the app-layer lock ports.
type lockAcquirer interface {
	Acquire() (func() error, error)
}

// indexedPresenceLocker is the writer lock of checkpoint and run, extended with
// their mutable index. Acquire takes writer presence and opens the index under it,
// so the services' existing Acquire, which runs before any scan, probe or child,
// also finishes index preparation first. The release it returns closes the index
// before releasing presence, so a draining collector cannot overlap the index's use.
//
// A healthy index needs nothing more, and writers stay parallel under presence. A
// corrupt one (sqliteindex.ErrCorrupt) gets one recovery cycle. Presence excludes
// collectors, not peer writers, so it cannot authorize deleting files a peer may
// already have replaced; the cycle therefore moves to collector exclusion, which
// drains every writer:
//
//  1. the failed open has closed its handles; release this writer's presence (never
//     wait for other writers while still holding it);
//  2. acquire collector exclusion; sqliteindex.RecoverCorrupt re-diagnoses under it
//     and removes only an index that is still corrupt or stale, keeping a peer's healthy
//     replacement and refusing newer, unavailable or unsafe state;
//  3. release collector exclusion, reacquire presence and open the current index
//     afresh.
//
// Any failed step, release included, ends the acquisition with its own cause, and
// a failed release never leads on to the next lease. A second failure after the
// cycle is returned, not retried.
type indexedPresenceLocker struct {
	presence  lockAcquirer
	collector lockAcquirer
	layout    paths.Layout
	index     *writerIndex
	// notify reports a completed discard through the command's diagnostic stream.
	notify func(string)
}

// indexRecoveredNotice is the warning a writer prints after it discarded a corrupt
// index. The index is acceleration only, so nothing durable was lost; the scan that
// follows refills it.
const indexRecoveredNotice = "warning: the worktree index was corrupt; awa discarded it and is rebuilding it from the worktree (no stored evidence was affected)"

func (l indexedPresenceLocker) Acquire() (func() error, error) {
	release, err := l.presence.Acquire()
	if err != nil {
		return nil, err
	}
	openErr := l.index.open()
	if openErr == nil {
		return l.releaser(release), nil
	}
	if !errors.Is(openErr, sqliteindex.ErrCorrupt) {
		return nil, lockrelease.Join(tagIndexOpen(openErr), release())
	}
	if rerr := release(); rerr != nil {
		return nil, lockrelease.Join(tagIndexOpen(openErr), rerr)
	}

	discarded, err := l.recover()
	if err != nil {
		return nil, err
	}

	release, err = l.presence.Acquire()
	if err != nil {
		return nil, err
	}
	if openErr := l.index.open(); openErr != nil {
		return nil, lockrelease.Join(tagIndexOpen(openErr), release())
	}
	if discarded && l.notify != nil {
		l.notify(indexRecoveredNotice)
	}
	return l.releaser(release), nil
}

// recover runs the destructive step under collector exclusion and releases it. A
// failed release is reported even when recovery itself succeeded, so the caller
// never proceeds to reacquire presence after it.
func (l indexedPresenceLocker) recover() (bool, error) {
	release, err := l.collector.Acquire()
	if err != nil {
		return false, withContext(err, "recovering the corrupt worktree index")
	}
	discarded, rerr := sqliteindex.RecoverCorrupt(l.layout)
	if rerr != nil {
		rerr = tagIndexOpen(fmt.Errorf("recovering the corrupt worktree index: %w", rerr))
	}
	if err := lockrelease.Join(rerr, release()); err != nil {
		return false, err
	}
	return discarded, nil
}

// releaser closes the index, then releases presence, so no index handle outlives
// the protection. The release is attempted whatever the close returned; a close
// failure is recorded on the index (see closeFailure) and the presence release's own
// result is returned, so neither failure is lost or reported as the other.
func (l indexedPresenceLocker) releaser(release func() error) func() error {
	return func() error {
		_ = l.index.Close()
		return release()
	}
}

// withContext prefixes the operation's own failure with what it was doing, keeping
// release failures as separate lockrelease entries so callers still split them out.
func withContext(err error, what string) error {
	released, primary := lockrelease.Split(err)
	if primary != nil {
		primary = fmt.Errorf("%s: %w", what, primary)
	}
	if len(released) == 0 {
		return primary
	}
	return errors.Join(append([]error{primary}, released...)...)
}
