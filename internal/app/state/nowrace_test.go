package state_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"awarer/internal/app/scanner"
	"awarer/internal/app/state"
	"awarer/internal/domain/config"
	"awarer/internal/domain/worktree"
	"awarer/internal/infra/blake3hash"
	"awarer/internal/infra/worktreefs"
	"awarer/internal/scantest"
)

// TestNowContentRaceDegradesToContentChanged verifies that when a current-
// workspace file changes between the ephemeral scan and a diff content read, the
// read fails with ErrContentChanged (so diff degrades that one file to
// "unavailable") rather than a generic error that would abort the whole diff.
func TestNowContentRaceDegradesToContentChanged(t *testing.T) {
	root := t.TempDir()
	proj := scantest.InitProject(t, root)
	scantest.Write(t, root, "calc.go", "package calc\n")

	hasher := blake3hash.New()
	resolver := state.NewResolver(state.Deps{
		Scanner: scanner.New(worktreefs.New(), hasher, nil),
		Hasher:  hasher,
	})

	rs, err := resolver.Resolve(context.Background(), state.Ref{Kind: state.RefNow},
		state.NowContext{Project: proj, Config: config.Defaults(), NeedContent: true})
	if err != nil {
		t.Fatalf("Resolve now: %v", err)
	}

	p, err := worktree.ParseRelPath("calc.go")
	if err != nil {
		t.Fatalf("ParseRelPath: %v", err)
	}
	var scanned worktree.Entry
	cur, err := rs.Manifest(context.Background())
	if err != nil {
		t.Fatalf("Manifest: %v", err)
	}
	for cur.Next() {
		if e, ok := cur.Record().Entry(); ok && e.Path.Equal(p) {
			scanned = e
		}
	}
	if err := cur.Err(); err != nil {
		t.Fatalf("manifest cursor: %v", err)
	}
	_ = cur.Close()
	if scanned.Content.IsZero() {
		t.Fatalf("calc.go not found in now scan")
	}

	// Mutate the file after the scan, then read its content for a diff: the
	// scanner's verified opener detects the change, and ReadContent must surface it as
	// ErrContentChanged, not a raw error.
	scantest.Write(t, root, "calc.go", "package calc\n// changed after scan\n")

	if err := rs.ReadContent(context.Background(), p, scanned.Content, io.Discard); !errors.Is(err, state.ErrContentChanged) {
		t.Fatalf("racing now read: got %v, want ErrContentChanged", err)
	}
}

// countingSink records how many bytes a ReadContent streamed into it and can be told
// to fail.
type countingSink struct {
	n    int
	fail error
}

func (c *countingSink) Write(p []byte) (int, error) {
	if c.fail != nil {
		return 0, c.fail
	}
	c.n += len(p)
	return len(p), nil
}

// cancelOnWrite cancels a context on each write it forwards.
type cancelOnWrite struct {
	w      *countingSink
	cancel context.CancelFunc
}

func (c cancelOnWrite) Write(p []byte) (int, error) {
	c.cancel()
	return c.w.Write(p)
}

// TestNowReadContentStreamsAndClassifiesLiveChange is the live changed-content
// control for the streamed read: an unchanged file streams every byte and verifies,
// a file that grew after the scan still reads as ErrContentChanged after its bytes
// were streamed, a sink failure is reported as the sink's error rather than
// being mistaken for a live change, and so is a cancellation during the read.
func TestNowReadContentStreamsAndClassifiesLiveChange(t *testing.T) {
	root := t.TempDir()
	proj := scantest.InitProject(t, root)
	original := strings.Repeat("package calc\n", 64)
	scantest.Write(t, root, "calc.go", original)

	hasher := blake3hash.New()
	resolver := state.NewResolver(state.Deps{Scanner: scanner.New(worktreefs.New(), hasher, nil), Hasher: hasher})
	rs, err := resolver.Resolve(context.Background(), state.Ref{Kind: state.RefNow},
		state.NowContext{Project: proj, Config: config.Defaults(), NeedContent: true})
	if err != nil {
		t.Fatalf("Resolve now: %v", err)
	}
	defer func() { _ = rs.Close() }()
	p, _ := worktree.ParseRelPath("calc.go")
	cur, err := rs.Manifest(context.Background())
	if err != nil {
		t.Fatalf("Manifest: %v", err)
	}
	var scanned worktree.Entry
	for cur.Next() {
		if e, ok := cur.Record().Entry(); ok && e.Path.Equal(p) {
			scanned = e
		}
	}
	_ = cur.Close()

	var ok countingSink
	if err := rs.ReadContent(context.Background(), p, scanned.Content, &ok); err != nil || ok.n != len(original) {
		t.Fatalf("unchanged read: err=%v streamed %d of %d bytes", err, ok.n, len(original))
	}

	failure := errors.New("sink refused")
	if err := rs.ReadContent(context.Background(), p, scanned.Content, &countingSink{fail: failure}); !errors.Is(err, failure) || errors.Is(err, state.ErrContentChanged) {
		t.Fatalf("sink failure: got %v, want the sink's own error", err)
	}

	// A cancellation during the live read is an interruption, not a live change.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := &countingSink{}
	if err := rs.ReadContent(ctx, p, scanned.Content, cancelOnWrite{stop, cancel}); !errors.Is(err, context.Canceled) || errors.Is(err, state.ErrContentChanged) {
		t.Fatalf("cancelled live read: got %v, want context.Canceled only", err)
	}

	grown := strings.Repeat("// grown after the scan\n", 64<<10)
	scantest.Write(t, root, "calc.go", grown)
	var after countingSink
	if err := rs.ReadContent(context.Background(), p, scanned.Content, &after); !errors.Is(err, state.ErrContentChanged) {
		t.Fatalf("grown live file: got %v, want ErrContentChanged", err)
	}
}
