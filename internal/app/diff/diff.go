// Package diff implements the "awa diff" use case: the change set of "awa
// changes" plus a content diff for each change where content is available.
//
// Content loading is an explicit step that reads only the sides a change's byte
// eligibility requires: blob bytes for a checkpoint or recovery observation, the
// scanner's verified opener for "now"; a run observation owns no bytes. Every
// required byte is streamed through verification, but only the bytes the binary
// and size decisions need are retained, so a large binary or oversize side never
// materializes just to be reported as such. A missing
// blob a diff needs is storage corruption and fails the whole diff loudly; a
// current-workspace file that changed under the scan degrades that one file to
// "unavailable" rather than emitting misleading bytes.
package diff

import (
	"context"
	"errors"
	"fmt"

	"awarer/internal/app/state"
	"awarer/internal/domain/compare"
	"awarer/internal/domain/config"
	"awarer/internal/domain/worktree"
	"awarer/internal/infra/difftext"
)

// Availability classifies whether and how a change's content can be shown.
type Availability int

const (
	// Text: unified diff hunks are available in FileDiff.Hunks.
	Text Availability = iota
	// Binary: content differs but is binary; no text diff.
	Binary
	// HashOnly: content changed but is not stored, so no content diff.
	HashOnly
	// Skipped: a skipped/unavailable input; no content diff.
	Skipped
	// TypeChanged: the node changed kind; no content diff.
	TypeChanged
	// Metadata: a symlink/dir/rename change shown by metadata only.
	Metadata
	// Unavailable: content could not be read reliably (e.g. changed under scan).
	Unavailable
)

func (a Availability) String() string {
	switch a {
	case Text:
		return "text"
	case Binary:
		return "binary"
	case HashOnly:
		return "hash-only"
	case Skipped:
		return "skipped"
	case TypeChanged:
		return "type-changed"
	case Metadata:
		return "metadata"
	case Unavailable:
		return "unavailable"
	default:
		return "unknown"
	}
}

// FileDiff is a change paired with its rendered content diff hunks (or the reason
// there is none).
type FileDiff struct {
	Change       compare.Change
	Availability Availability
	// Hunks holds the single copy of rendered unified-diff hunks when Availability is
	// Text. Consumers assemble only the projection they need at their output boundary
	// via Header (streaming human output without copying hunks) or RenderText (single
	// unified string for JSON).
	Hunks string
	// Reason explains a non-text availability for human and JSON output.
	Reason string
}

// Header formats only the canonical "---"/"+++" file headers for a text diff using
// formatPath (nil keeps exact path names), preserving /dev/null for absent sides.
// Returns "" when the diff has no hunks.
func (fd FileDiff) Header(formatPath func(string) string) string {
	if fd.Availability != Text || fd.Hunks == "" {
		return ""
	}
	oldName := labelWith(fd.Change.OldPath, fd.Change.Status == compare.Added, formatPath)
	newName := labelWith(fd.Change.NewPath, fd.Change.Status == compare.Deleted, formatPath)
	return difftext.FormatHeader(oldName, newName)
}

// RenderText assembles the unified diff (headers plus verbatim hunks) with
// display-formatted path names while keeping /dev/null for absent sides. When
// formatPath is nil, exact path names are used.
func (fd FileDiff) RenderText(formatPath func(string) string) string {
	if fd.Availability != Text || fd.Hunks == "" {
		return ""
	}
	oldName := labelWith(fd.Change.OldPath, fd.Change.Status == compare.Added, formatPath)
	newName := labelWith(fd.Change.NewPath, fd.Change.Status == compare.Deleted, formatPath)
	return difftext.FormatUnified(oldName, newName, fd.Hunks)
}

// Service runs the diff use case. Construct it with New.
type Service struct {
	resolver *state.Resolver
}

// New builds the service from the shared state resolver.
func New(resolver *state.Resolver) *Service {
	if resolver == nil {
		panic("diff.New: resolver must not be nil")
	}
	return &Service{resolver: resolver}
}

// Request is one diff invocation. Algorithm selects the text diff engine; the
// caller resolves it from CLI/config/default before constructing the request, so
// exactly one effective algorithm reaches the engine.
type Request struct {
	Range         state.Range
	Now           state.NowContext
	DetectRenames bool
	PathFilters   []worktree.RelPath
	Context       int
	Algorithm     config.DiffAlgorithm
}

// StreamResult is the resolved range plus a live per-file diff cursor: the caller
// pulls one FileDiff at a time, so only a single file's bounded content diff is held
// in memory rather than the whole change set. It is the sole diff execution surface —
// there is no materializing counterpart that renders every file's diff at once. The
// caller owns Files and must Close it.
type StreamResult struct {
	Left  *state.ResolvedState
	Right *state.ResolvedState
	Files *FileDiffCursor
	// RenameDetection records whether rename pairing was requested and whether the
	// bounded presentation policy applied it, so the renderer can note when renames were
	// not detected (change set over the buffer limit). It is fixed once Stream returns.
	RenameDetection compare.RenameDetection
}

// Close releases everything the StreamResult owns in one call: first the per-file diff
// cursor (which closes the underlying change and manifest cursors and their file
// descriptors), then the resolved states (which remove any temp spill files behind a
// "now" scan). Doing both here — rather than making the caller close the cursor and the
// states separately — means a caller cannot release the cursor yet leak the spill
// directory. Safe to call more than once; every step's Close is idempotent.
func (r StreamResult) Close() error {
	var err error
	if r.Files != nil {
		err = r.Files.Close()
	}
	if e := r.Left.Close(); e != nil && err == nil {
		err = e
	}
	if e := r.Right.Close(); e != nil && err == nil {
		err = e
	}
	return err
}

// FileDiffCursor pulls one change from the underlying change stream and renders its
// content diff on demand, so a large diff never materializes every file at once.
// Each rendered FileDiff holds at most one file's diff, itself bounded by the text
// engine's per-file size cap. Its contract mirrors the manifest and change cursors:
// Next advances and reports availability, FileDiff is valid only after Next returned
// true, Err is sticky and tells a clean end of stream from a failure (including a
// corrupt-store error surfaced mid-stream), and Close releases the underlying
// change cursor and is safe to call more than once.
type FileDiffCursor struct {
	// ctx is the Stream call's context: the cursor is that call's continuation, so
	// content reads and the per-file and end-of-stream cancellation checks use it.
	ctx          context.Context
	svc          *Service
	changes      compare.ChangeCursor
	left, right  *state.ResolvedState
	contextLines int
	algorithm    config.DiffAlgorithm

	cur FileDiff
	err error
}

// Next advances to the next change and renders its file diff. A corrupt-store error
// (a missing/corrupt blob a content diff needs) is sticky and stops iteration,
// so the caller sees it through Err rather than a silent short stream.
func (c *FileDiffCursor) Next() bool {
	if c.err != nil {
		return false
	}
	if !c.changes.Next() {
		c.err = c.changes.Err()
		if c.err == nil {
			c.err = c.ctx.Err()
		}
		return false
	}
	fd, err := c.svc.fileDiff(c.ctx, c.left, c.right, c.changes.Change(), c.contextLines, c.algorithm)
	if err == nil {
		// A file rendered across a cancellation is not emitted as a successful result.
		err = c.ctx.Err()
	}
	if err != nil {
		c.err = err
		return false
	}
	c.cur = fd
	return true
}

// FileDiff returns the diff rendered by the last successful Next.
func (c *FileDiffCursor) FileDiff() FileDiff { return c.cur }

// Err returns the first error encountered (comparison or storage corruption).
func (c *FileDiffCursor) Err() error { return c.err }

// Close releases the underlying change cursor (and its manifest cursors).
func (c *FileDiffCursor) Close() error { return c.changes.Close() }

// ChangeStreamResult is the resolved range plus a change-only cursor: the changes
// without any file content diff. It backs the --stat summary path, which needs the
// change set's counts but not its content, so it must not pay for reading blobs or
// running the text diff engine. The caller owns Changes and must Close it.
type ChangeStreamResult struct {
	Left            *state.ResolvedState
	Right           *state.ResolvedState
	Changes         compare.ChangeCursor
	RenameDetection compare.RenameDetection
}

// Close releases the change cursor (and its manifest cursors) then the resolved states,
// in one call. Safe to call more than once; every step's Close is idempotent.
func (r ChangeStreamResult) Close() error {
	var err error
	if r.Changes != nil {
		err = r.Changes.Close()
	}
	if e := r.Left.Close(); e != nil && err == nil {
		err = e
	}
	if e := r.Right.Close(); e != nil && err == nil {
		err = e
	}
	return err
}

// openCompare is the shared front half of Stream and StreamChanges: it resolves the
// range and starts the merged change stream, with each added/deleted entry's missing
// side qualified from that side's recorded coverage. On any error the
// resolved states and manifest cursors are closed; on success ownership of the change
// cursor (and thus the manifest cursors) and the resolved states passes to the caller.
func (s *Service) openCompare(ctx context.Context, req Request) (*state.ResolvedState, *state.ResolvedState, compare.ChangeCursor, error) {
	left, right, err := s.resolver.ResolveRange(ctx, req.Range, req.Now)
	if err != nil {
		return nil, nil, nil, err
	}
	// Own the resolved states until ownership passes to the caller: close them on any
	// error path, disarm on the successful transfer.
	transferred := false
	defer func() {
		if !transferred {
			_ = left.Close()
			_ = right.Close()
		}
	}()

	cur, err := state.OpenComparison(ctx, left, right, compare.Options{DetectRenames: req.DetectRenames, PathFilters: req.PathFilters})
	if err != nil {
		return nil, nil, nil, err
	}
	transferred = true
	return left, right, cur, nil
}

// StreamChanges resolves the range and returns a change-only cursor — the change set
// without any content diff — for the --stat summary path. It renders no file content, so
// it never reads a blob or runs the text diff engine just to count changes.
func (s *Service) StreamChanges(ctx context.Context, req Request) (ChangeStreamResult, error) {
	left, right, cur, err := s.openCompare(ctx, req)
	if err != nil {
		return ChangeStreamResult{}, err
	}
	return ChangeStreamResult{Left: left, Right: right, Changes: cur, RenameDetection: compare.RenameDetectionOf(cur)}, nil
}

// Stream resolves the range and returns a per-file diff cursor over the merged
// manifest streams. Unlike Run it does not render every file up front: each file's
// content diff is produced only as the caller pulls it, so peak memory is one file's
// bounded diff rather than the whole Files slice. Ownership of the manifest cursors
// passes to the returned cursor; the caller's Close releases them.
func (s *Service) Stream(ctx context.Context, req Request) (StreamResult, error) {
	if !req.Algorithm.Valid() {
		return StreamResult{}, fmt.Errorf("unknown diff algorithm %q", req.Algorithm)
	}
	left, right, cur, err := s.openCompare(ctx, req)
	if err != nil {
		return StreamResult{}, err
	}
	return StreamResult{
		Left:  left,
		Right: right,
		Files: &FileDiffCursor{
			ctx:          ctx,
			svc:          s,
			changes:      cur,
			left:         left,
			right:        right,
			contextLines: req.Context,
			algorithm:    req.Algorithm,
		},
		RenameDetection: compare.RenameDetectionOf(cur),
	}, nil
}

// fileDiff renders one change. It returns an error only for storage corruption
// (a missing/corrupt blob a content diff needs); every other "no diff" case is
// expressed as an Availability, not an error.
func (s *Service) fileDiff(ctx context.Context, left, right *state.ResolvedState, c compare.Change, contextLines int, algorithm config.DiffAlgorithm) (FileDiff, error) {
	fd := FileDiff{Change: c}

	switch c.Status {
	case compare.Skipped:
		fd.Availability = Skipped
		fd.Reason = c.Note
		return fd, nil
	case compare.TypeChanged:
		fd.Availability = TypeChanged
		fd.Reason = fmt.Sprintf("type changed: %s -> %s", c.OldKind, c.NewKind)
		return fd, nil
	case compare.Renamed:
		fd.Availability = Metadata
		fd.Reason = "renamed (content unchanged)"
		return fd, nil
	}

	// Non-regular changes (symlink, dir) carry no content diff.
	kind := c.NewKind
	if c.Status == compare.Deleted {
		kind = c.OldKind
	}
	if kind != worktree.KindRegular {
		fd.Availability = Metadata
		if kind == worktree.KindSymlink {
			fd.Reason = fmt.Sprintf("symlink target: %s -> %s", c.OldSymlink, c.NewSymlink)
		} else {
			fd.Reason = "no content diff"
		}
		return fd, nil
	}

	// A regular modify with an unchanged content hash is a metadata-only change
	// (mode or traversal): there are no differing bytes to diff, so report what
	// changed rather than rendering an empty body.
	if c.OldContent == c.NewContent {
		fd.Availability = Metadata
		fd.Reason = metadataReason(c)
		return fd, nil
	}

	// The comparison's per-change eligibility is the only gate before reading, so an
	// operand's kind matters only on a side this change needs: a run on the unread
	// side of an added or deleted file does not block the other side's bytes.
	if !c.ContentDiffAvailable {
		fd.Availability = HashOnly
		fd.Reason = "hash-only content unavailable"
		return fd, nil
	}

	// Each required side streams through its verified read in full — a fallback never
	// skips integrity — while difftext.Input keeps only what the binary and size
	// decisions need: the classification prefix always, the whole text only while it
	// can still be diffed. The old side is read first, so its read outcome keeps
	// precedence; once it settles the result as binary or too large, the new side is
	// still read and verified but its text is not retained. An absent side stays empty.
	oldIn := difftext.NewInput(true)
	if c.Status != compare.Added {
		if err := left.ReadContent(ctx, c.OldPath, c.OldContent, oldIn); err != nil {
			if errors.Is(err, state.ErrContentChanged) {
				fd.Availability = Unavailable
				fd.Reason = "old content changed during read"
				return fd, nil
			}
			return FileDiff{}, err
		}
	}
	newIn := difftext.NewInput(!oldIn.Binary() && !oldIn.Oversize())
	if c.Status != compare.Deleted {
		if err := right.ReadContent(ctx, c.NewPath, c.NewContent, newIn); err != nil {
			if errors.Is(err, state.ErrContentChanged) {
				fd.Availability = Unavailable
				fd.Reason = "new content changed during read"
				return fd, nil
			}
			return FileDiff{}, err
		}
	}

	// Binary classification wins over the size limit, as it always has: valid binary
	// content on either side is reported as binary even when a side is also too large.
	if oldIn.Binary() || newIn.Binary() {
		fd.Availability = Binary
		fd.Reason = "binary content changed"
		return fd, nil
	}
	// Verified differing content past the per-side text limit is the engine's
	// ErrTooLarge outcome, decided here without materializing it.
	if oldIn.Oversize() || newIn.Oversize() {
		fd.Availability = Unavailable
		fd.Reason = "diff too large"
		return fd, nil
	}
	oldBytes, oldOK := oldIn.Text()
	newBytes, newOK := newIn.Text()
	if !oldOK || !newOK {
		return FileDiff{}, errors.New("diff: a text-eligible side was not retained")
	}

	hunks, err := renderHunks(algorithm, oldBytes, newBytes, contextLines)
	if err != nil {
		if errors.Is(err, difftext.ErrTooLarge) {
			fd.Availability = Unavailable
			fd.Reason = "diff too large"
			return fd, nil
		}
		return FileDiff{}, err
	}
	fd.Availability = Text
	fd.Hunks = hunks
	return fd, nil
}

// renderHunks dispatches to the selected text diff engine. This is the single
// selection point between the two engines: the rest of fileDiff — the binary,
// hash-only, size, and content-availability gates — is identical regardless of
// algorithm. An unknown algorithm fails loudly rather than silently rendering
// Myers: the chosen engine is part of the diff's evidence, so a wiring error
// must not be masked by a default.
func renderHunks(algorithm config.DiffAlgorithm, old, new []byte, contextLines int) (string, error) {
	switch algorithm {
	case config.DiffMyers:
		return difftext.UnifiedHunks(old, new, contextLines)
	case config.DiffHistogram:
		return difftext.UnifiedHistogramHunks(old, new, contextLines)
	default:
		return "", fmt.Errorf("unknown diff algorithm %q", algorithm)
	}
}

// metadataReason describes a metadata-only change: a mode change (carried
// structurally) takes precedence, then any traversal note the comparison
// recorded, falling back to a generic phrase.
func metadataReason(c compare.Change) string {
	if c.ModeChanged() {
		return fmt.Sprintf("mode changed %04o -> %04o", c.OldMode, c.NewMode)
	}
	if c.Note != "" {
		return c.Note
	}
	return "metadata changed"
}

// labelWith names a diff side, using /dev/null for an absent side.
func labelWith(p worktree.RelPath, absent bool, formatPath func(string) string) string {
	if absent || p.IsZero() {
		return "/dev/null"
	}
	if formatPath != nil {
		return formatPath(p.String())
	}
	return p.String()
}
