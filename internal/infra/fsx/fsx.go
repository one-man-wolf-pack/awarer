package fsx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"awarer/internal/domain/paths"
)

// ErrUnsafeRelPath is returned by OpenNoFollowAt when rel is not a clean,
// root-relative, slash-separated path: empty, absolute, backslash-bearing, or
// containing a "", ".", or ".." component. Rejecting it makes the root boundary the
// helper's own guarantee rather than caller discipline — a component-wise open can
// never traverse outside root. The Native operations return it for the same forms
// under the host's separator rule, where a Unix backslash is an ordinary character.
var ErrUnsafeRelPath = errors.New("fsx: rel must be a clean slash-separated path within root")

// ErrUnsafeName is returned by the directory-relative helpers when a file name is
// not a single path component (empty, ".", "..", or separator-bearing). Rejecting it
// keeps a name argument from escaping the verified directory it is meant to act in.
var ErrUnsafeName = errors.New("fsx: name must be a single path component")

// ErrNotDirectory is returned by ReadDirNoFollow when the opened store path is not a
// directory. A non-directory where a store directory belongs is corruption, which a
// caller can map to its own store-corruption sentinel.
var ErrNotDirectory = errors.New("fsx: not a directory")

// ErrNotRegular is returned by OpenRegularNoFollowAt when the target is a special node
// (a FIFO, device or socket) rather than a regular file. It is rejected from its
// metadata, before any open could wait for a FIFO peer or touch a device.
var ErrNotRegular = errors.New("fsx: not a regular file")

// ErrDeletePending reports that a removable read found its file in the last instant
// of another process's removal, when Windows still holds the name but refuses every
// new open. The file is going, not refusing access: a reader that treats a vanished
// leaf as released treats this the same way. Only Windows reports it.
var ErrDeletePending = errors.New("fsx: file is being deleted")

// hasNonDirectoryAncestorUnder reports whether some ancestor of rel under root is
// demonstrably a plain non-directory — the condition that makes rel unopenable no matter
// what sits at its own name.
//
// The first such component decides, because everything below it is absent on account of
// it. A walk that finds none means rel is simply missing, which is not this function's
// answer to give.
//
// It never resolves a link, and that is why it walks rel's components outward-in rather
// than simply Lstat-ing the parent. Lstat does not follow the FINAL component, but it
// does follow every one before it: a single Lstat of `link/file/child`'s parent silently
// resolves `link` and then reports on `file`, so the answer would rest on having followed
// exactly what must not be followed. Stopping at the first symlink is what makes the
// claim honest rather than merely usually right.
//
// A symlink therefore ends the walk with no answer. It is not a directory in its own
// right, yet it may well name one, and finding out would mean resolving it. The caller
// then surfaces the platform's original error, which is the honest outcome: the only
// claim this function may make is one it can see without following anything, and an
// unproven claim of corruption is worse than a plain error.
//
// root is the trusted anchor and is not inspected, the same boundary CheckNoSymlinkPath
// draws: only the tree below root must be symlink-free, and a link in the path used to
// reach root is the caller's own business. Without that boundary the walk would climb
// into the machine's layout and refuse to answer for ordinary locations — /var is a
// symlink on darwin, so every path under it would be undecidable.
//
// It lives here rather than beside its one caller in the fallback because nothing about
// it is platform-specific. It is the question the fallback has to ask because Windows
// reports "an ancestor is a file" and "an ancestor is missing" with a single status, and
// asking it in portable code is what lets the answer be tested on any host.
func hasNonDirectoryAncestorUnder(root, rel string) bool {
	parts := strings.Split(rel, "/")
	cur := root
	// The leaf is the caller's target, not an ancestor of it.
	for _, c := range parts[:len(parts)-1] {
		cur = filepath.Join(cur, c)
		fi, err := os.Lstat(cur)
		switch {
		case err != nil:
			// Absent, or unreadable: everything below it is missing on account of that,
			// which is an absence rather than a non-directory.
			return false
		case fi.Mode()&os.ModeSymlink != 0:
			return false
		case !fi.IsDir():
			return true
		}
	}
	return false
}

// checkLeafName enforces that name is a single path component, safe to pass to a
// directory-relative *at operation.
func checkLeafName(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return ErrUnsafeName
	}
	return nil
}

// checkNativeName is checkLeafName under the host's own name rule: a backslash is an
// ordinary character in a Unix name, while Windows refuses it and every other name it
// cannot address as written (see nativeNameProblem). It is for worktree names — read
// from a directory listing or recorded from one.
func checkNativeName(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsRune(name, '/') {
		return ErrUnsafeName
	}
	if problem := nativeNameProblem(name); problem != "" {
		return &NativeNameError{Name: name, Problem: problem, err: ErrUnsafeName}
	}
	return nil
}

// NativeNameError is a native-rule refusal of a name the host cannot address as an
// ordinary file name. It wraps ErrUnsafeName or ErrUnsafeRelPath, so callers keep
// classifying by those, and carries the offending component and why, so a caller
// refusing work on a recorded path can name the limitation precisely.
type NativeNameError struct {
	Name    string
	Problem string
	err     error
}

func (e *NativeNameError) Error() string { return fmt.Sprintf("%v: %q %s", e.err, e.Name, e.Problem) }

// Unwrap returns the sentinel the refusal is classified by.
func (e *NativeNameError) Unwrap() error { return e.err }

// RelUnder converts abs into a slash-separated path relative to root, suitable for
// OpenNoFollowAt. It errors if abs is not within root, so a caller anchoring a
// no-follow open at a trusted root cannot accidentally point it outside. Anchoring
// at the project root (rather than a store subdirectory) means every component down
// to the file — including .awa and the store subdirs — is checked for a symlink,
// while symlinks above the root, which the caller already trusts, are followed.
func RelUnder(root, abs string) (string, error) {
	rel, err := filepath.Rel(root, abs)
	if err != nil {
		return "", err
	}
	rel = filepath.ToSlash(rel)
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return "", fmt.Errorf("%w: %s is not within %s", ErrUnsafeRelPath, abs, root)
	}
	return rel, nil
}

// splitRel splits a clean slash-separated rel into its parent directory and final
// component. A rel with no slash has an empty parent (the component sits at the root).
func splitRel(rel string) (dir, base string) {
	if i := strings.LastIndex(rel, "/"); i >= 0 {
		return rel[:i], rel[i+1:]
	}
	return "", rel
}

// OpenDirNoFollow opens the directory at relDir under root through the component-wise
// no-follow traversal and confirms the opened descriptor is a directory, returning
// it. A symlinked component fails (ELOOP) and a non-directory at the path fails with
// ErrNotDirectory, so the returned fd is a real directory inside the project — safe
// to list or to use as the parent for a directory-relative operation. The caller
// closes it.
func OpenDirNoFollow(root, relDir string) (*os.File, error) {
	if err := checkRel(relDir); err != nil {
		return nil, err
	}
	return openDirNoFollow(root, relDir)
}

// openDirNoFollow is OpenDirNoFollow without the path check.
func openDirNoFollow(root, relDir string) (*os.File, error) {
	f, err := openNoFollowAt(root, relDir)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !info.IsDir() {
		_ = f.Close()
		return nil, fmt.Errorf("%w: %s", ErrNotDirectory, filepath.Join(root, filepath.FromSlash(relDir)))
	}
	return f, nil
}

// ReadDirNoFollow lists the directory at relDir under root, opening it through the
// component-wise no-follow traversal so a symlinked directory (checkpoints/ replaced
// by a link to an outside copy) is rejected instead of silently listing foreign
// contents, and a non-directory is rejected as ErrNotDirectory. The listing is taken
// from the opened directory descriptor, not re-resolved by path.
func ReadDirNoFollow(root, relDir string) ([]os.DirEntry, error) {
	f, err := OpenDirNoFollow(root, relDir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return f.ReadDir(-1)
}

// dirEntryBatch bounds how many directory entries the streaming iterators read per
// syscall, so streaming a very large directory holds only a batch in memory at once.
const dirEntryBatch = 1024

// EachDirEntryAt streams the entries of an already-open directory to fn in bounded
// batches, so a directory holding a very large number of entries costs O(batch) memory
// rather than O(entries). fn returning an error stops the walk and propagates it, as
// does a read error.
//
// It takes a descriptor rather than a path because a caller may have opened the
// directory under rules of its own — the project root as a trusted anchor, or a
// worktree name that is legal on the platform but not a store-style relative path. Path
// grammar therefore stays with the callers that need it, and this operation owns only
// the batching. The caller opened the descriptor and still closes it.
func EachDirEntryAt(dir *os.File, fn func(os.DirEntry) error) error {
	for {
		batch, rerr := dir.ReadDir(dirEntryBatch)
		for _, e := range batch {
			if ferr := fn(e); ferr != nil {
				return ferr
			}
		}
		if rerr == io.EOF {
			return nil
		}
		if rerr != nil {
			return rerr
		}
	}
}

// EachDirEntryNoFollow streams the entries of the directory at relDir under root to fn,
// reading them from the same no-follow directory descriptor ReadDirNoFollow opens (see
// it for the safety rationale) through EachDirEntryAt's bounded batches. Unlike
// ReadDirNoFollow it never materializes the whole listing, so a directory holding a very
// large number of entries costs O(batch) memory rather than O(entries) — the property
// bounded callers (run-cache count and newest-first iteration) rely on when many entries
// share one shard. fn returning an error stops the walk and propagates it; a missing
// directory surfaces as the OpenDirNoFollow error.
func EachDirEntryNoFollow(root, relDir string, fn func(os.DirEntry) error) error {
	f, err := OpenDirNoFollow(root, relDir)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return EachDirEntryAt(f, fn)
}

// TreeSize is the logical length of the regular files under one tree, as observed
// during a single enumeration. Complete is false when some descendant could not be
// stat'ed, opened, or listed, so Bytes holds only the lengths that were established
// and is a lower bound. It describes files as enumerated, not an atomic snapshot.
type TreeSize struct {
	Bytes    int64
	Complete bool
}

// SizeTreeAt sums the logical lengths of the regular files at or beneath name under
// dir. It reads metadata only — no file is opened and no payload is read — and
// descends through no-follow directory descriptors, reading each directory in
// EachDirEntryAt's bounded batches. Directory sizes, symlinks (never their targets),
// and special nodes contribute nothing.
//
// A name absent from the start or a descendant that vanishes mid-walk is known
// absence: it adds zero and keeps the measurement complete. A descendant that cannot
// be stat'ed, opened, or listed marks the result incomplete and the walk continues
// with the rest. A failure to stat or open name itself establishes nothing and is
// returned as an error, as is cancellation of ctx — a cancelled walk is never a
// partial measurement.
func SizeTreeAt(ctx context.Context, dir *os.File, name string) (TreeSize, error) {
	s, err := sizeTree(ctx, dir, name, TreeLimits{})
	if err != nil {
		return TreeSize{}, err
	}
	return TreeSize{Bytes: s.Bytes, Complete: !s.Unreadable}, nil
}

// TreeLimits bounds one SizeTreeWithin walk. MaxEntries caps the directory entries
// examined (each costs one no-follow stat); MaxDepth caps how many nested directories
// are open at once along one path, name itself being the first, and with them the
// descriptors and listing batches held. A zero field is unlimited.
type TreeLimits struct {
	MaxEntries int64
	MaxDepth   int
}

// BoundedTreeSize is a TreeSize whose incompleteness is typed. Bytes is the sum of
// the regular-file lengths established before the walk ended, Entries how many
// entries were examined. Each flag names one reason Bytes is only a lower bound over
// the inspected files: the entry budget ran out (the walk stopped), a directory lay
// beyond MaxDepth (its contents were skipped), or a descendant could not be stat'ed,
// opened, or listed.
type BoundedTreeSize struct {
	Bytes              int64
	Entries            int64
	EntryBudgetReached bool
	DepthLimitReached  bool
	Unreadable         bool
}

// Complete reports whether every entry beneath the tree was measured.
func (s BoundedTreeSize) Complete() bool {
	return !s.EntryBudgetReached && !s.DepthLimitReached && !s.Unreadable
}

// SizeTreeWithin is SizeTreeAt under explicit work bounds: it holds scalar totals,
// at most MaxDepth open directories and their listing batches, and never the file
// list. Reaching a limit ends or narrows the walk and is reported in the result, never
// as an error; failures on name itself and cancellation are errors exactly as in
// SizeTreeAt.
func SizeTreeWithin(ctx context.Context, dir *os.File, name string, lim TreeLimits) (BoundedTreeSize, error) {
	return sizeTree(ctx, dir, name, lim)
}

// SizeDirWithin is SizeTreeWithin for the contents of a directory the caller already
// opened under rules of its own (EachDirEntryAt's reason for taking a descriptor).
// The open directory is the walk's first level and is not itself counted as an
// examined entry. Descendants are addressed by the native names their listings
// return, so a Unix name containing a backslash is measured rather than refused —
// the walk serves worktree directories, whose names follow the platform, not store
// path grammar. An entry whose name is in skip is left out at any depth, neither
// examined nor entered, so a caller can keep protected subtrees outside the figure.
// Limits, gaps, and errors are exactly SizeTreeWithin's; only cancellation is
// returned as an error, since the directory itself is already open.
func SizeDirWithin(ctx context.Context, d *os.File, lim TreeLimits, skip map[string]bool) (BoundedTreeSize, error) {
	if err := ctx.Err(); err != nil {
		return BoundedTreeSize{}, err
	}
	w := sizeWalk{ctx: ctx, lim: lim, native: true, skip: skip}
	if err := w.dir(d, 1); err != nil && !errors.Is(err, errEntryBudget) {
		return BoundedTreeSize{}, err
	}
	return w.out, nil
}

// errEntryBudget unwinds a sizing walk whose entry budget is spent.
var errEntryBudget = errors.New("fsx: sizing entry budget reached")

func sizeTree(ctx context.Context, dir *os.File, name string, lim TreeLimits) (BoundedTreeSize, error) {
	if err := ctx.Err(); err != nil {
		return BoundedTreeSize{}, err
	}
	if err := checkLeafName(name); err != nil {
		return BoundedTreeSize{}, err
	}
	mode, size, err := LstatAt(dir, name)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return BoundedTreeSize{}, nil
		}
		return BoundedTreeSize{}, err
	}
	w := sizeWalk{ctx: ctx, lim: lim}
	w.out.Entries = 1
	switch {
	case mode.IsRegular():
		w.out.Bytes = size
	case mode.IsDir():
		sub, err := openDirAt(dir, name)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return w.out, nil
			}
			return BoundedTreeSize{}, err
		}
		err = w.dir(sub, 1)
		_ = sub.Close()
		if err != nil && !errors.Is(err, errEntryBudget) {
			return BoundedTreeSize{}, err
		}
	}
	return w.out, nil
}

// sizeWalk is one sizing walk's scalar state. native selects checkNativeName over
// checkLeafName for the names the walk lists; skip names entries left out entirely.
type sizeWalk struct {
	ctx    context.Context
	lim    TreeLimits
	native bool
	skip   map[string]bool
	out    BoundedTreeSize
}

// checkName applies the walk's name rule to one listed child.
func (w *sizeWalk) checkName(name string) error {
	if w.native {
		return checkNativeName(name)
	}
	return checkLeafName(name)
}

// dir adds the regular-file lengths beneath the open directory d, which sits depth
// levels below the walk's root. Only cancellation and errEntryBudget are returned;
// every other failure is folded into out.Unreadable.
func (w *sizeWalk) dir(d *os.File, depth int) error {
	err := EachDirEntryAt(d, func(e os.DirEntry) error {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		if w.skip[e.Name()] {
			return nil
		}
		if w.lim.MaxEntries > 0 && w.out.Entries >= w.lim.MaxEntries {
			w.out.EntryBudgetReached = true
			return errEntryBudget
		}
		w.out.Entries++
		name := e.Name()
		if w.checkName(name) != nil {
			w.out.Unreadable = true
			return nil
		}
		mode, size, err := lstatAt(d, name)
		switch {
		case errors.Is(err, os.ErrNotExist):
			return nil
		case err != nil:
			w.out.Unreadable = true
			return nil
		case mode.IsRegular():
			w.out.Bytes += size
			return nil
		case !mode.IsDir():
			return nil
		}
		if w.lim.MaxDepth > 0 && depth >= w.lim.MaxDepth {
			w.out.DepthLimitReached = true
			return nil
		}
		sub, err := openDirAt(d, name)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				w.out.Unreadable = true
			}
			return nil
		}
		defer func() { _ = sub.Close() }()
		return w.dir(sub, depth+1)
	})
	if err != nil {
		if cerr := w.ctx.Err(); cerr != nil {
			return cerr
		}
		if errors.Is(err, errEntryBudget) {
			return err
		}
		// A listing that failed part-way established only the lengths already added.
		w.out.Unreadable = true
	}
	return nil
}

const publishTempPrefix = ".tmp-"

// IsPublishTempName must not be widened past the two forms CreateTempAt produces — to
// a bare prefix test, say: a caller reclaiming a crashed publication treats a match as
// publisher-owned and would delete a foreign file that merely looks similar.
func IsPublishTempName(name string) bool {
	rest, ok := strings.CutPrefix(name, publishTempPrefix)
	if !ok {
		return false
	}
	first, second, dashed := strings.Cut(rest, "-")
	return isDecimal(first) && (!dashed || isDecimal(second))
}

func isDecimal(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range []byte(s) {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// PublishBytesNoFollow atomically and exclusively writes data as name inside relDir
// under root, all through verified directory descriptors so neither the temp file,
// the hard-link publish, nor the directory creation can be redirected by a symlinked
// store ancestor. It fails with an os.ErrExist-wrapped error if name already exists
// (the exclusivity callers rely on to detect a collision). It is built on the
// platform *at primitives, so it is itself platform-independent.
func PublishBytesNoFollow(root, relDir, name string, data []byte, perm os.FileMode) error {
	dir, err := MkdirAllNoFollow(root, relDir, paths.DirPerm)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return PublishBytesAt(dir, name, data, perm)
}

// PublishBytesAt is PublishBytesNoFollow's publishing half, taking an already-open
// directory rather than a path it resolves itself. It fails with an
// os.ErrExist-wrapped error if name already exists.
//
// How strong "at" is depends on the platform, and a caller must not assume more than
// the platform gives. Where the *at primitives below it are real (darwin, linux,
// freebsd) the write lands in the directory the caller holds, not in whatever occupies
// its path by the time the bytes arrive. Where they fall back to joining dir.Name()
// (fsx_other.go) the path is re-resolved, so this is an anchoring CONVENIENCE there,
// not an identity guarantee: a caller whose correctness depends on writing into one
// specific inode must verify that identity itself, and must state the weaker guarantee
// it has.
func PublishBytesAt(dir *os.File, name string, data []byte, perm os.FileMode) (err error) {
	if err := checkLeafName(name); err != nil {
		return err
	}
	tmp, tmpName, err := CreateTempAt(dir, publishTempPrefix)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tmp.Close()
			_ = RemoveAt(dir, tmpName)
		}
	}()
	if err := writeTemp(tmp, data, perm); err != nil {
		return err
	}
	if err := LinkAt(dir, tmpName, dir, name); err != nil {
		return err
	}
	committed = true
	_ = RemoveAt(dir, tmpName)
	return SyncDir(dir)
}

// PublishStreamNoFollow is PublishBytesNoFollow for a payload produced by a
// writer callback rather than an in-memory buffer: it creates a temp file in
// relDir, lets write stream the contents into it, then atomically and exclusively
// hard-links it to name (failing with os.ErrExist if name already exists). It lets
// a large payload (a manifest) be persisted without first materializing it whole
// in memory. write must not retain or close the writer.
func PublishStreamNoFollow(root, relDir, name string, perm os.FileMode, write func(io.Writer) error) (err error) {
	if err := checkLeafName(name); err != nil {
		return err
	}
	dir, err := MkdirAllNoFollow(root, relDir, paths.DirPerm)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return publishStreamVia(dir, dir, name, perm, write)
}

// PublishStreamStagedNoFollow is PublishStreamNoFollow with the temp file staged in
// stageRelDir instead of beside its final name: write fills a temp file there, and only
// the finished, synced file is hard-linked into relDir as name (failing with os.ErrExist
// if name already exists). It is for a directory whose every entry is read as published
// state — the lock directory — where a publisher's empty or partial temp file must never
// appear. Both directories are reached no-follow and created on demand, and they must be
// on one filesystem: a hard link cannot cross devices, and that failure is returned, not
// worked around. A staged file that disappears before the link (removed as an orphan by
// cleanup) fails the publication; nothing is published from it.
func PublishStreamStagedNoFollow(root, stageRelDir, relDir, name string, perm os.FileMode, write func(io.Writer) error) error {
	if err := checkLeafName(name); err != nil {
		return err
	}
	dest, err := MkdirAllNoFollow(root, relDir, paths.DirPerm)
	if err != nil {
		return err
	}
	defer func() { _ = dest.Close() }()
	stage, err := MkdirAllNoFollow(root, stageRelDir, paths.DirPerm)
	if err != nil {
		return err
	}
	defer func() { _ = stage.Close() }()
	return publishStreamVia(stage, dest, name, perm, write)
}

// publishStreamVia streams a payload into a temp file created in stage, then
// hard-links it exclusively into dest as name and removes the temp name. stage and
// dest may be the same directory. Durability is the published name's: the file is
// synced before the link and dest is synced after it.
func publishStreamVia(stage, dest *os.File, name string, perm os.FileMode, write func(io.Writer) error) error {
	tmp, tmpName, err := CreateTempAt(stage, publishTempPrefix)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tmp.Close()
			_ = RemoveAt(stage, tmpName)
		}
	}()
	if err := writeTempStream(tmp, write, perm); err != nil {
		return err
	}
	if err := LinkAt(stage, tmpName, dest, name); err != nil {
		return err
	}
	committed = true
	_ = RemoveAt(stage, tmpName)
	return SyncDir(dest)
}

// ReplaceBytesNoFollow atomically writes data as name inside relDir under root,
// replacing any existing file, through verified directory descriptors. Like
// PublishBytesNoFollow it cannot be redirected by a symlinked store ancestor; unlike
// it, the rename overwrites rather than failing on an existing target.
func ReplaceBytesNoFollow(root, relDir, name string, data []byte, perm os.FileMode) (err error) {
	if err := checkLeafName(name); err != nil {
		return err
	}
	dir, err := MkdirAllNoFollow(root, relDir, paths.DirPerm)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return ReplaceBytesAt(dir, name, data, perm)
}

// ReplaceBytesAt is ReplaceBytesNoFollow's replacing half, taking an already-open
// directory: it atomically renames a complete temp over name and syncs dir.
func ReplaceBytesAt(dir *os.File, name string, data []byte, perm os.FileMode) (err error) {
	return replaceBytesAt(dir, name, data, perm, RenameAt)
}

// ReplaceReadBytesNoFollow is ReplaceBytesNoFollow for a small mutable file that
// concurrent readers open through OpenRemovableNoFollowAt — the run store's key
// pointer, and nothing else. A reader still holding the old file keeps reading its
// old bytes; a fresh open finds the complete replacement, never a missing name or a
// partial file.
//
// Unix rename already behaves that way. On Windows MoveFileEx refuses to replace a
// file any reader holds open, however the reader shares it, so there the final
// rename replaces with POSIX semantics instead; see renameReplacingReaders. A
// filesystem without those semantics, or a refused access, is the rename's error —
// nothing retries, deletes the target first or copies over it.
func ReplaceReadBytesNoFollow(root, relDir, name string, data []byte, perm os.FileMode) error {
	if err := checkLeafName(name); err != nil {
		return err
	}
	dir, err := MkdirAllNoFollow(root, relDir, paths.DirPerm)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return replaceBytesAt(dir, name, data, perm, renameReplacingReaders)
}

// replaceBytesAt writes a complete temp beside name and installs it with rename.
func replaceBytesAt(dir *os.File, name string, data []byte, perm os.FileMode,
	rename func(dir *os.File, oldName string, newDir *os.File, newName string) error) (err error) {
	if err := checkLeafName(name); err != nil {
		return err
	}
	tmp, tmpName, err := CreateTempAt(dir, publishTempPrefix)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tmp.Close()
			_ = RemoveAt(dir, tmpName)
		}
	}()
	if err := writeTemp(tmp, data, perm); err != nil {
		return err
	}
	if err := rename(dir, tmpName, dir, name); err != nil {
		return err
	}
	committed = true
	return SyncDir(dir)
}

// OpenParentDirNoFollow opens the directory holding rel's final component,
// descending no-follow from root. A rel with no slash sits directly at the root,
// whose "parent directory" is the root itself — a case the component-wise helpers
// cannot express, because an empty rel is not a valid path. Centralizing it here
// keeps every caller that acts on a root-level entry from having to special-case
// it, and from quietly getting ErrUnsafeRelPath when it forgets. The caller closes
// the returned file.
func OpenParentDirNoFollow(root, rel string) (*os.File, error) {
	if err := checkParentRel(rel); err != nil {
		return nil, err
	}
	return openParentDirNoFollow(root, rel)
}

// checkParentRel applies the store rule to rel's parent only, the part the parent
// helpers traverse; the leaf is the caller's to check when it acts on it.
func checkParentRel(rel string) error {
	if relDir, _ := splitRel(rel); relDir != "" {
		return checkRel(relDir)
	}
	return nil
}

// openParentDirNoFollow is OpenParentDirNoFollow for a rel its caller already checked.
func openParentDirNoFollow(root, rel string) (*os.File, error) {
	relDir, _ := splitRel(rel)
	if relDir == "" {
		return os.Open(root)
	}
	return openDirNoFollow(root, relDir)
}

// MkdirParentAllNoFollow is OpenParentDirNoFollow for a write that may need the
// parent chain created first. It creates missing components with perm and returns
// the leaf; a root-level entry needs nothing created.
func MkdirParentAllNoFollow(root, rel string, perm os.FileMode) (*os.File, error) {
	if err := checkParentRel(rel); err != nil {
		return nil, err
	}
	return mkdirParentAllNoFollow(root, rel, perm)
}

// mkdirParentAllNoFollow is MkdirParentAllNoFollow for a rel its caller already checked.
func mkdirParentAllNoFollow(root, rel string, perm os.FileMode) (*os.File, error) {
	relDir, _ := splitRel(rel)
	if relDir == "" {
		return os.Open(root)
	}
	return mkdirAllNoFollow(root, relDir, perm)
}

// maxSymlinkTargetBytes bounds a symlink target awa will read or write. Real
// targets are path-sized; anything beyond this is a corrupt or hostile record, not
// a reason to allocate without limit.
const maxSymlinkTargetBytes = 1 << 16

// tempReplacePrefix names the same-directory temp file an atomic replacement goes
// through. It is dotted so an ordinary listing does not surface it, and prefixed so
// a human who does see one knows awa left it.
const tempReplacePrefix = ".awa-tmp-"

// ReplaceFileAt atomically installs a regular file named name inside dir, through
// a temp file created in that same directory and renamed over the target. The
// same-directory temp is what makes the rename atomic: a rename across filesystems
// is not, and a destination is left holding either its old bytes or the complete
// new ones, never a half-written file.
//
// write streams the replacement bytes. verify then reads them back from the very
// descriptor they were written to — not by re-opening the path — so what is
// verified is what will be renamed into place, with no window for a swap between
// the check and the install. A verify failure removes the temp and leaves the
// destination untouched.
//
// perm is applied to the temp before it is installed, so the file is never briefly
// visible at the destination with the wrong mode.
//
// Unlike the publish helpers above it does NOT fsync the destination directory
// after the rename, and that is deliberate: its callers write replaceable output —
// the USER's worktree during a restore, a documentation export directory — rather
// than awa's durable state. A crash that loses the rename loses work that can simply
// be run again (a restore's recovery observation records the state from before it,
// and an export is regenerated from the binary), whereas fsyncing a directory per
// written path would charge every one of them for durability it does not need.
//
// That omission is also what makes this the install of choice for a caller whose
// final step must not fail late: the successful rename is the last operation, so
// every error this can report happens while the destination still holds its old
// node, and no caller needs a protocol for withdrawing a file it was told failed.
func ReplaceFileAt(dir *os.File, name string, perm os.FileMode, write func(io.Writer) error, verify func(io.Reader) error) (err error) {
	if err := checkLeafName(name); err != nil {
		return err
	}
	return replaceFileAt(dir, name, perm, write, verify)
}

// replaceFileAt is ReplaceFileAt for a name its caller already checked. The temp name
// is minted here and the final rename takes name unchecked, so the caller's rule is
// the only one that decides which names may be installed.
func replaceFileAt(dir *os.File, name string, perm os.FileMode, write func(io.Writer) error, verify func(io.Reader) error) (err error) {
	tmp, tmpName, err := CreateTempAt(dir, tempReplacePrefix)
	if err != nil {
		return err
	}
	installed := false
	defer func() {
		if !installed {
			_ = tmp.Close()
			_ = RemoveAt(dir, tmpName)
		}
	}()
	if err := write(tmp); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if verify != nil {
		if _, err := tmp.Seek(0, io.SeekStart); err != nil {
			return err
		}
		if err := verify(tmp); err != nil {
			return err
		}
	}
	if err := tmp.Chmod(perm); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// From here the temp is closed; a rename failure still needs the temp removed,
	// so keep installed false until the rename succeeds.
	if err := renameAt(dir, tmpName, dir, name); err != nil {
		_ = RemoveAt(dir, tmpName)
		installed = true // already removed; do not remove twice through the deferred path
		return err
	}
	installed = true
	return nil
}

// ReplaceSymlinkAt atomically installs a symlink named name under dir pointing at
// target, through a same-directory temp link renamed over the destination. Like
// ReplaceFileAt it leaves the destination holding either its old node or the
// complete new link. The target is written verbatim and never resolved.
func ReplaceSymlinkAt(dir *os.File, name, target string) (err error) {
	if err := checkLeafName(name); err != nil {
		return err
	}
	return replaceSymlinkAt(dir, name, target)
}

// replaceSymlinkAt is ReplaceSymlinkAt for a name its caller already checked.
func replaceSymlinkAt(dir *os.File, name, target string) (err error) {
	if target == "" {
		return fmt.Errorf("fsx: refusing to install symlink %s with an empty target", name)
	}
	if len(target) > maxSymlinkTargetBytes {
		return fmt.Errorf("fsx: symlink target for %s exceeds %d bytes", name, maxSymlinkTargetBytes)
	}
	// Mint a unique temp name the same way ReplaceFileAt does: create and
	// immediately remove a temp file, then take its name for the link. Doing it
	// through CreateTempAt keeps one source of uniqueness and O_EXCL collision
	// handling rather than a second naming scheme.
	tmp, tmpName, err := CreateTempAt(dir, tempReplacePrefix)
	if err != nil {
		return err
	}
	_ = tmp.Close()
	if err := RemoveAt(dir, tmpName); err != nil {
		return err
	}
	if err := SymlinkAt(dir, target, tmpName); err != nil {
		return err
	}
	installed := false
	defer func() {
		if !installed {
			_ = RemoveAt(dir, tmpName)
		}
	}()
	if err := renameAt(dir, tmpName, dir, name); err != nil {
		return err
	}
	installed = true
	return nil
}

// writeTemp writes data to the open temp file, fsyncs it, sets its final mode, and
// closes it, so the published file is durable with the intended permissions.
func writeTemp(tmp *os.File, data []byte, perm os.FileMode) error {
	return writeTempStream(tmp, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	}, perm)
}

// writeTempStream streams a payload into tmp via the write callback, then syncs,
// chmods, and closes it. It is the shared finalize step for the byte and stream
// publish/replace helpers, so durability (fsync) and the read-only mode are applied
// identically however the payload was produced.
func writeTempStream(tmp *os.File, write func(io.Writer) error, perm os.FileMode) error {
	if err := write(tmp); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	return tmp.Close()
}

// checkNativeRel is checkRel under the host's own separator rule: rel is still a
// clean, root-relative path whose components "/" separates on every platform, but
// each component is checked by checkNativeName. A Unix backslash therefore stays part
// of the one component that holds it — never a separator, never an escape — while on
// Windows, where it is the native separator, rel is refused exactly as checkRel
// refuses it, as is any component Windows cannot address as an ordinary name — a
// drive spelling, a reserved device name, a name it would silently shorten — since
// joining it under root would reach another target or none.
func checkNativeRel(rel string) error {
	if rel == "" || strings.HasPrefix(rel, "/") {
		return ErrUnsafeRelPath
	}
	for _, c := range strings.Split(rel, "/") {
		var ne *NativeNameError
		switch err := checkNativeName(c); {
		case err == nil:
		case errors.As(err, &ne):
			return &NativeNameError{Name: ne.Name, Problem: ne.Problem, err: ErrUnsafeRelPath}
		default:
			return ErrUnsafeRelPath
		}
	}
	return nil
}

// checkRel enforces the OpenNoFollowAt contract on rel.
func checkRel(rel string) error {
	if rel == "" || strings.HasPrefix(rel, "/") || strings.Contains(rel, `\`) {
		return ErrUnsafeRelPath
	}
	for _, c := range strings.Split(rel, "/") {
		if c == "" || c == "." || c == ".." {
			return ErrUnsafeRelPath
		}
	}
	return nil
}
