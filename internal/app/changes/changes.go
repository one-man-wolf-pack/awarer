// Package changes implements the "awa changes" use case: resolve a range of
// states and report the change set between them.
//
// It is a thin application service over two collaborators it does not own: the
// state resolver (which knows repositories, the scanner, config, and cwd) and
// the pure comparison model. It loads no content — "changes" summarizes what
// differs; rendering a content diff is the separate diff use case.
package changes

import (
	"context"

	"awarer/internal/app/state"
	"awarer/internal/domain/compare"
	"awarer/internal/domain/worktree"
)

// Service runs the changes use case. Construct it with New.
type Service struct {
	resolver *state.Resolver
}

// New builds the service from the shared state resolver.
func New(resolver *state.Resolver) *Service {
	if resolver == nil {
		panic("changes.New: resolver must not be nil")
	}
	return &Service{resolver: resolver}
}

// Request is one changes invocation: the range to compare, the context needed to
// resolve "now", and the comparison options.
type Request struct {
	Range         state.Range
	Now           state.NowContext
	DetectRenames bool
	PathFilters   []worktree.RelPath
}

// Result is the resolved range plus the change set between the two states.
type Result struct {
	Left      *state.ResolvedState
	Right     *state.ResolvedState
	ChangeSet compare.ChangeSet
}

// Close releases the resolved states' resources (temp spill files behind a "now"
// scan). It is safe to call more than once.
func (r Result) Close() error {
	err := r.Left.Close()
	if e := r.Right.Close(); e != nil && err == nil {
		err = e
	}
	return err
}

// Run is the materialized form of Stream: the same comparison, with each
// added/deleted entry's missing side qualified and every proof stream verified,
// collected into a ChangeSet for callers that need the whole report. It performs
// no writes: a "now" side is an ephemeral scan that publishes no checkpoint. Human
// output uses Stream and a count-only caller uses Summarize, so neither collects
// the set.
func (s *Service) Run(ctx context.Context, req Request) (Result, error) {
	sr, err := s.Stream(ctx, req)
	if err != nil {
		return Result{}, err
	}
	cs, err := compare.CollectChangeSet(sr.Changes)
	if err != nil {
		_ = sr.Close()
		return Result{}, err
	}
	return Result{Left: sr.Left, Right: sr.Right, ChangeSet: cs}, nil
}

// SummaryResult is the resolved range plus the counts of the change set between
// them, with no change retained. The caller owns the resolved states and must Close.
type SummaryResult struct {
	Left    *state.ResolvedState
	Right   *state.ResolvedState
	Summary compare.Summary
}

// Close releases the resolved states' resources. It is safe to call more than once.
func (r SummaryResult) Close() error {
	err := r.Left.Close()
	if e := r.Right.Close(); e != nil && err == nil {
		err = e
	}
	return err
}

// Summarize is the count-only form of Stream: the same qualified comparison, drained
// to its end — so every proof stream is verified and cancellation is checked before
// a count is published — and reduced to its Summary without collecting the changes.
// It agrees with Run's ChangeSet.Summary for the same request. On error the resolved
// states are closed and no counts are returned.
func (s *Service) Summarize(ctx context.Context, req Request) (SummaryResult, error) {
	sr, err := s.Stream(ctx, req)
	if err != nil {
		return SummaryResult{}, err
	}
	sum, err := compare.SummarizeChanges(sr.Changes)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		_ = sr.Close()
		return SummaryResult{}, err
	}
	return SummaryResult{Left: sr.Left, Right: sr.Right, Summary: sum}, nil
}

// StreamResult is the resolved range plus a live change cursor. It is the
// streaming counterpart of Result: the caller pulls change events one at a time
// (accumulating only bounded stats and the output it prints) rather than holding
// the whole change set, so a large drift never materializes in memory. The caller
// owns Changes and must Close it.
type StreamResult struct {
	Left    *state.ResolvedState
	Right   *state.ResolvedState
	Changes compare.ChangeCursor
	// RenameDetection records whether rename pairing was requested and whether the
	// bounded presentation policy applied it, so the renderer can note when renames were
	// not detected (change set over the buffer limit). It is fixed once Stream returns.
	RenameDetection compare.RenameDetection
}

// Close releases everything the StreamResult owns in one call: first the change cursor
// (which closes the underlying manifest cursors and their file descriptors), then the
// resolved states (which remove any temp spill files behind a "now" scan). Doing both
// here — rather than making the caller close the cursor and the states separately —
// means a caller cannot release the cursor yet leak the spill directory. Safe to call
// more than once; every step's Close is idempotent.
func (r StreamResult) Close() error {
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

// Stream resolves both sides of the range and returns a change cursor over their
// merged manifest streams. Unlike Run it does not collect the changes: the caller
// drives the cursor, so the human renderer prints each change as it is pulled and
// keeps only bounded summary counts. Ownership of the underlying manifest cursors
// passes to the returned cursor; the caller's Close releases them.
func (s *Service) Stream(ctx context.Context, req Request) (StreamResult, error) {
	left, right, err := s.resolver.ResolveRange(ctx, req.Range, req.Now)
	if err != nil {
		return StreamResult{}, err
	}
	// Own the resolved states until they are handed to the caller in the StreamResult:
	// close them on any error path, disarm on the successful transfer.
	transferred := false
	defer func() {
		if !transferred {
			_ = left.Close()
			_ = right.Close()
		}
	}()

	// The shared comparison front also qualifies each added/deleted entry's missing
	// side from that side's recorded coverage; it closes what it opened on error.
	cur, err := state.OpenComparison(ctx, left, right, compare.Options{DetectRenames: req.DetectRenames, PathFilters: req.PathFilters})
	if err != nil {
		return StreamResult{}, err
	}
	transferred = true
	return StreamResult{Left: left, Right: right, Changes: cur, RenameDetection: compare.RenameDetectionOf(cur)}, nil
}
