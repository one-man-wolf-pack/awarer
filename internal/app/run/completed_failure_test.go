package run_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"awarer/internal/domain/runcache"
)

var errInjected = errors.New("injected recording failure")

// failingRecordStore makes each capture session fail at one recording stage.
// stage selects it: "finalize", "commit" (nothing published), "commit-after-publish"
// (the real commit published, then failure is reported — an unconfirmed outcome),
// or "capture" (the capture sinks refuse every write).
type failingRecordStore struct {
	runcache.Store
	stage string
}

func (s *failingRecordStore) Begin(limits runcache.CaptureLimits) (runcache.PendingRun, error) {
	p, err := s.Store.Begin(limits)
	if err != nil {
		return nil, err
	}
	return &failingPending{PendingRun: p, stage: s.stage}, nil
}

type failingPending struct {
	runcache.PendingRun
	stage string
}

type refusingWriter struct{ err error }

func (w refusingWriter) Write([]byte) (int, error) { return 0, w.err }

func (p *failingPending) Stdout() io.Writer {
	if p.stage == "capture" {
		return refusingWriter{errInjected}
	}
	return p.PendingRun.Stdout()
}

func (p *failingPending) Stderr() io.Writer {
	if p.stage == "capture" {
		return refusingWriter{errInjected}
	}
	return p.PendingRun.Stderr()
}

func (p *failingPending) Finalize() (runcache.OutputCapture, runcache.OutputCapture, error) {
	if p.stage == "finalize" {
		return runcache.OutputCapture{}, runcache.OutputCapture{}, errInjected
	}
	return p.PendingRun.Finalize()
}

func (p *failingPending) Commit(ctx context.Context, entry runcache.RunEntry, obs runcache.RunObservations) error {
	switch p.stage {
	case "commit":
		_ = p.Discard()
		return errInjected
	case "commit-after-publish":
		if err := p.PendingRun.Commit(ctx, entry, obs); err != nil {
			return err
		}
		return errInjected
	}
	return p.PendingRun.Commit(ctx, entry, obs)
}

func storedRuns(t *testing.T, h *harness) int {
	t.Helper()
	ids, err := h.store.ListRefs(context.Background())
	if err != nil {
		t.Fatalf("listing runs: %v", err)
	}
	return len(ids)
}

// TestRecordingFailureKeepsTheCompletedOutcome injects a failure at each recording
// stage after a side-effecting child exited 7. The run fails as awa's, yet its
// Result keeps the child's actual exit and window, names no run (nothing is
// confirmed), executes the child exactly once, and publishes nothing — or, when the
// failure came after publication, still claims no record it could not confirm.
func TestRecordingFailureKeepsTheCompletedOutcome(t *testing.T) {
	for _, tc := range []struct {
		stage, wantErr string
		stored         int
		observed       bool
	}{
		{"capture", "capturing its output", 0, false},
		{"finalize", "finalizing its captured output", 0, false},
		{"commit", "publishing its record", 0, true},
		{"commit-after-publish", "publishing its record", 1, true},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			store := &failingRecordStore{stage: tc.stage}
			h := newHarness(t, withStoreDecorator(func(inner runcache.Store) runcache.Store {
				store.Store = inner
				return store
			}))
			defer h.cleanup()
			h.write(t, "input.txt", "v1")
			h.runner.stdout, h.runner.stderr = "child-out\n", "child-err\n"
			h.runner.exit = runcache.ExitStatus{Kind: runcache.ExitNormal, Code: 7}
			h.mutateFile("input.txt", "v2")

			req := h.request("side-effect")
			var out, errOut bytes.Buffer
			req.Stdout, req.Stderr = &out, &errOut
			res, err := h.svc.Run(context.Background(), req)

			if !errors.Is(err, errInjected) || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want the injected failure at %q", err, tc.wantErr)
			}
			if h.runner.calls != 1 {
				t.Errorf("runner calls = %d, want exactly one execution", h.runner.calls)
			}
			if res.ExitCode != 7 || res.Execution.Exit.Code != 7 || res.Execution.StartedAt.IsZero() {
				t.Errorf("result = exit %d / %+v started %v, want the child's 7 and its window", res.ExitCode, res.Execution.Exit, res.Execution.StartedAt)
			}
			if !res.RunID.IsZero() || res.Recorded || res.Written {
				t.Errorf("result claims a record: id %s recorded %v written %v", res.RunID, res.Recorded, res.Written)
			}
			if res.Delivery != nil {
				t.Errorf("delivery = %v, want none: the display received everything", res.Delivery)
			}
			if out.String() != "child-out\n" || errOut.String() != "child-err\n" {
				t.Errorf("display got %q / %q, want the child's streams once", out.String(), errOut.String())
			}
			// The post-run scan runs only once output was finalized; a failure before it
			// leaves mutation unobserved, never clean.
			switch got := res.Execution.Mutation; {
			case tc.observed && !got.Changed():
				t.Errorf("mutation = %v, want the observed change kept", got.Outcome())
			case !tc.observed && got.Outcome() != runcache.MutationUnobserved:
				t.Errorf("mutation = %v, want unobserved", got.Outcome())
			}
			if n := storedRuns(t, h); n != tc.stored {
				t.Errorf("stored runs = %d, want %d", n, tc.stored)
			}
		})
	}
}

// shortDisplay accepts one byte less than each write and reports no error.
type shortDisplay struct{ got bytes.Buffer }

func (s *shortDisplay) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	s.got.Write(p[:len(p)-1])
	return len(p) - 1, nil
}

// TestDisplayFailureDoesNotStopCaptureOrRewriteTheRecord: a display that refuses or
// short-writes the child's output is reported as the run's delivery failure, while
// capture still receives every byte, the record publishes with the child's own exit
// 0 and output, and the run itself does not fail.
func TestDisplayFailureDoesNotStopCaptureOrRewriteTheRecord(t *testing.T) {
	errBroken := errors.New("display broken")
	for _, tc := range []struct {
		name    string
		display io.Writer
		want    error
	}{
		{"failing", refusingWriter{errBroken}, errBroken},
		{"short", &shortDisplay{}, io.ErrShortWrite},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			defer h.cleanup()
			h.runner.stdout = "line1\nline2\n"
			req := h.request("echo", tc.name)
			req.Stdout = tc.display
			res, err := h.svc.Run(context.Background(), req)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if !errors.Is(res.Delivery, tc.want) {
				t.Fatalf("delivery = %v, want %v", res.Delivery, tc.want)
			}
			if !res.Recorded || res.RunID.IsZero() || res.ExitCode != 0 {
				t.Fatalf("result = recorded %v id %s exit %d, want the recorded child exit 0", res.Recorded, res.RunID, res.ExitCode)
			}
			rc, err := h.svc.OpenStdout(res.RunID)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = rc.Close() }()
			stored, err := io.ReadAll(rc)
			if err != nil {
				t.Fatal(err)
			}
			if string(stored) != "line1\nline2\n" {
				t.Errorf("stored stdout = %q, want every byte the child wrote", stored)
			}
		})
	}
}

// TestUncapturedRunsAndCleanRunsKeepTheirOutcome are the controls: a
// capture-disabled run records nothing and still reports a failed display, and an
// ordinary run with a working display reports no failure at all.
func TestUncapturedRunsAndCleanRunsKeepTheirOutcome(t *testing.T) {
	h := newHarness(t)
	defer h.cleanup()
	h.cfg.Run.CaptureOutput = false
	h.runner.exit = runcache.ExitStatus{Kind: runcache.ExitNormal, Code: 3}
	req := h.request("echo", "uncaptured")
	errBroken := errors.New("display broken")
	req.Stdout = refusingWriter{errBroken}
	res, err := h.svc.Run(context.Background(), req)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !errors.Is(res.Delivery, errBroken) || res.Recorded || !res.RunID.IsZero() || res.ExitCode != 3 {
		t.Errorf("capture-disabled = delivery %v recorded %v id %s exit %d", res.Delivery, res.Recorded, res.RunID, res.ExitCode)
	}

	h.cfg.Run.CaptureOutput = true
	var out bytes.Buffer
	clean := h.request("echo", "clean")
	clean.Stdout = &out
	res, err = h.svc.Run(context.Background(), clean)
	if err != nil || res.Delivery != nil || !res.Recorded || out.String() != h.runner.stdout {
		t.Errorf("clean run = err %v delivery %v recorded %v display %q", err, res.Delivery, res.Recorded, out.String())
	}
}

// TestUnavailableOutcomeKeepsTheKnownStartOnly: a child that started and wrote its
// output, but whose outcome the wait could not establish, keeps its start and its
// displayed output with the error. It is never recorded, names no run, and claims
// no finish time; a genuine start failure, by contrast, reports no start at all.
func TestUnavailableOutcomeKeepsTheKnownStartOnly(t *testing.T) {
	h := newHarness(t)
	defer h.cleanup()
	h.runner.stdout = "partial-out\n"
	h.runner.outcomeUnavailable = true
	req := h.request("echo", "unknown")
	var out bytes.Buffer
	req.Stdout = &out
	res, err := h.svc.Run(context.Background(), req)
	if !errors.Is(err, runcache.ErrOutcomeUnavailable) {
		t.Fatalf("err = %v, want the unavailable outcome", err)
	}
	ex := res.Execution
	if !ex.OutcomeUnavailable || ex.StartedAt.IsZero() || !ex.FinishedAt.IsZero() {
		t.Errorf("execution = unavailable %v started %v finished %v, want only the start known", ex.OutcomeUnavailable, ex.StartedAt, ex.FinishedAt)
	}
	if !res.RunID.IsZero() || res.Recorded || res.Written || storedRuns(t, h) != 0 {
		t.Errorf("an unknown outcome was recorded: id %s recorded %v written %v", res.RunID, res.Recorded, res.Written)
	}
	if out.String() != "partial-out\n" || h.runner.calls != 1 {
		t.Errorf("display %q after %d call(s), want the output once from one execution", out.String(), h.runner.calls)
	}

	h.runner.outcomeUnavailable, h.runner.startErr = false, true
	res, err = h.svc.Run(context.Background(), h.request("echo", "never"))
	if !errors.Is(err, runcache.ErrStartFailed) || !res.Execution.StartedAt.IsZero() || res.Execution.OutcomeUnavailable {
		t.Errorf("start failure = %v with execution %+v, want no start", err, res.Execution)
	}
}

// TestEitherStreamsEchoedDisplayFailureIsDeliveryOnly: whichever stream's failed
// display the runner reports as its wait error — as os/exec does for an uncaptured
// display — it is the delivery failure already kept, never a second failure of the
// run.
func TestEitherStreamsEchoedDisplayFailureIsDeliveryOnly(t *testing.T) {
	h := newHarness(t)
	defer h.cleanup()
	h.cfg.Run.CaptureOutput = false
	h.runner.stderr = "err\n"
	h.runner.echoStderrFailure = true
	errOut, errErr := errors.New("stdout display broken"), errors.New("stderr display broken")
	req := h.request("echo", "echoed")
	req.Stdout, req.Stderr = refusingWriter{errOut}, refusingWriter{errErr}
	res, err := h.svc.Run(context.Background(), req)
	if err != nil {
		t.Fatalf("Run = %v, want the echoed display failure kept as delivery only", err)
	}
	if !errors.Is(res.Delivery, errOut) || res.Execution.StartedAt.IsZero() {
		t.Errorf("delivery = %v started %v, want the first display failure and the run's facts", res.Delivery, res.Execution.StartedAt)
	}
}
