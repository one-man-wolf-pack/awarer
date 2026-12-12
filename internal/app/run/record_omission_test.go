package run_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"testing"
	"time"

	apprun "awarer/internal/app/run"
	"awarer/internal/app/scanner"
	"awarer/internal/domain/config"
	"awarer/internal/domain/runcache"
	"awarer/internal/infra/projfs"
)

// scopeRecorder records the waiver every input scan receives, so a test can prove an
// effect-only omission never reaches the input boundary.
type scopeRecorder struct {
	inner  apprun.Scanner
	waived [][]string
}

func (s *scopeRecorder) Scan(ctx context.Context, project projfs.Project, cfg config.Config, scope config.ScanScope, opts scanner.Options) (scanner.Result, error) {
	s.waived = append(s.waived, slices.Clone(scope.Waived))
	return s.inner.Scan(ctx, project, cfg, scope, opts)
}

func newOmissionHarness(t *testing.T) (*harness, *waiverRecordingObserver, *scopeRecorder) {
	t.Helper()
	obs := &waiverRecordingObserver{}
	scans := &scopeRecorder{}
	h := newHarness(t,
		withEffectObserverDecorator(func(inner apprun.EffectObserver) apprun.EffectObserver {
			obs.inner = inner
			return obs
		}),
		withScannerDecorator(func(inner apprun.Scanner) apprun.Scanner {
			scans.inner = inner
			return scans
		}))
	t.Cleanup(h.cleanup)
	h.write(t, "main.src", "v1")
	return h, obs, scans
}

func recording(h *harness, dirs []string, argv ...string) apprun.Request {
	req := h.request(argv...)
	req.Policy.Record = true
	req.RecordEffectOmissions = dirs
	return req
}

func TestRecordOmissionPrunesBothEffectObservationsOnly(t *testing.T) {
	h, obs, scans := newOmissionHarness(t)
	// The enclosing root exists; only the omitted directory below it is created by the
	// child, so its creation must not reach the signature. (Creating the root itself
	// would be an honest change to observed effect state.)
	h.writeUnder(t, "target/keep.txt", "x")
	h.runner.onRun = func() { h.writeUnder(t, "target/gen/out.bin", h.runner.stdout) }
	dirs := []string{"target/gen"}

	var ids []runcache.RunID
	for i := range 2 {
		obs.calls, scans.waived = nil, nil
		res, err := h.svc.Run(context.Background(), recording(h, dirs, "build"))
		if err != nil {
			t.Fatal(err)
		}
		if h.runner.calls != i+1 || !res.Recorded || res.Written || res.Status == runcache.CacheHit {
			t.Fatalf("recording %d: calls=%d recorded=%v written=%v status=%v, want a fresh non-reusable record", i, h.runner.calls, res.Recorded, res.Written, res.Status)
		}
		if !reflect.DeepEqual(obs.calls, [][]string{dirs, dirs}) {
			t.Fatalf("effect observations pruned %q, want the omission at both pre and post", obs.calls)
		}
		for _, w := range scans.waived {
			if len(w) != 0 {
				t.Fatalf("an input scan received the effect-only omission as a waiver: %q", scans.waived)
			}
		}
		if res.Execution.EffectGuard.Outcome() != runcache.EffectGuardUnchanged {
			t.Fatalf("effect guard = %v: creating only the omitted directory must not reach the signature", res.Execution.EffectGuard.Outcome())
		}
		if res.Reuse.Kind() != runcache.ReuseRecordOnly || res.Reuse.Reason() != runcache.ReasonRecordOnly {
			t.Fatalf("reuse = %v (%v), want deliberate record-only history", res.Reuse, res.Reuse.Reason())
		}
		stored, err := h.store.Get(res.RunID)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(stored.RecordEffectOmissions.Dirs, dirs) || stored.KeyInput.Validation != nil {
			t.Fatalf("stored omissions=%v validation=%v", stored.RecordEffectOmissions.Dirs, stored.KeyInput.Validation)
		}
		ids = append(ids, res.RunID)
	}
	if ids[0] == ids[1] {
		t.Fatal("two recordings produced one record")
	}

	obs.calls = nil
	ordinary, err := h.svc.Run(context.Background(), h.request("build"))
	if err != nil {
		t.Fatal(err)
	}
	if ordinary.Status == runcache.CacheHit || h.runner.calls != 3 {
		t.Fatalf("an ordinary request was served from a reduced record: status=%v calls=%d", ordinary.Status, h.runner.calls)
	}
	for _, w := range obs.calls {
		if len(w) != 0 {
			t.Fatalf("an ordinary request inherited the omission: %q", obs.calls)
		}
	}
}

func TestRecordOmissionKeepsNeighbouringEffectsVisible(t *testing.T) {
	for name, path := range map[string]string{
		"similarly named sibling": "target/gen2/x",
		"another watched root":    "node_modules/pkg/index.js",
		"the enclosing root":      "target/report.txt",
	} {
		t.Run(name, func(t *testing.T) {
			h, _, _ := newOmissionHarness(t)
			h.writeUnder(t, "target/keep.txt", "x")
			h.runner.onRun = func() {
				h.writeUnder(t, "target/gen/out.bin", "x")
				h.writeUnder(t, path, "x")
			}
			res, err := h.svc.Run(context.Background(), recording(h, []string{"target/gen"}, "build"))
			if err != nil {
				t.Fatal(err)
			}
			if res.Execution.EffectGuard.Outcome() != runcache.EffectGuardChanged {
				t.Fatalf("effect guard = %v, want the neighbouring change observed", res.Execution.EffectGuard.Outcome())
			}
		})
	}
}

// The access witness: an unreadable omitted subtree inside a watched root is never
// opened, so the observation stays available; the plain-recording control fails closed.
func TestRecordOmissionNeverOpensTheOmittedSubtree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("permission-denied directories are a Unix witness")
	}
	h, _, _ := newOmissionHarness(t)
	h.writeUnder(t, "target/gen/old.bin", "x")
	locked := filepath.Join(h.rootAbs, "target", "gen")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	plain := h.request("build")
	plain.Policy.Record = true
	control, err := h.svc.Run(context.Background(), plain)
	if err != nil {
		t.Fatal(err)
	}
	if control.Execution.KeyInput.Effect.Status() != runcache.EffectUnavailable {
		t.Fatal("the unreadable subtree must make a plain recording's effect state unavailable, or this test proves nothing")
	}
	res, err := h.svc.Run(context.Background(), recording(h, []string{"target/gen"}, "build"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Execution.KeyInput.Effect.Status() != runcache.EffectObserved || res.Execution.EffectGuard.Outcome() != runcache.EffectGuardUnchanged {
		t.Fatalf("effect=%v guard=%v, want the omitted subtree pruned before it was opened", res.Execution.KeyInput.Effect.Status(), res.Execution.EffectGuard.Outcome())
	}
}

func TestRecordOmissionRequiresAnExplicitRecording(t *testing.T) {
	for name, policy := range map[string]apprun.Policy{
		"plain run": {},
		"no-cache":  {NoCache: true},
		"refresh":   {Refresh: true},
	} {
		t.Run(name, func(t *testing.T) {
			h, obs, scans := newOmissionHarness(t)
			req := h.request("build")
			req.Policy = policy
			req.RecordEffectOmissions = []string{"target/gen"}
			_, err := h.svc.Run(context.Background(), req)
			if !errors.Is(err, apprun.ErrRecordOmissionWithoutRecord) {
				t.Fatalf("err = %v, want the record-only refusal", err)
			}
			if h.runner.calls != 0 || len(obs.calls) != 0 || len(scans.waived) != 0 {
				t.Fatalf("refusal came after work: calls=%d effects=%d scans=%d", h.runner.calls, len(obs.calls), len(scans.waived))
			}
		})
	}
}

func TestRecordOmissionLeavesAnIndependentEntryEligible(t *testing.T) {
	h, _, _ := newOmissionHarness(t)
	first, err := h.svc.Run(context.Background(), h.request("build"))
	if err != nil || !first.Written {
		t.Fatalf("ordinary run written=%v err=%v", first.Written, err)
	}
	if _, err := h.svc.Run(context.Background(), recording(h, []string{"target/gen"}, "build")); err != nil {
		t.Fatal(err)
	}
	hit, err := h.svc.Run(context.Background(), h.request("build"))
	if err != nil {
		t.Fatal(err)
	}
	if hit.Status != runcache.CacheHit || hit.RunID != first.RunID || h.runner.calls != 2 {
		t.Fatalf("status=%v id=%v calls=%d, want the independent entry replayed", hit.Status, hit.RunID, h.runner.calls)
	}
}

func TestRecordOmissionComposesWithValidationWithoutBorrowingItsAuthority(t *testing.T) {
	h, obs, scans := newOmissionHarness(t)
	h.cfg.Run.Validation = []config.ValidationPolicy{{Name: "check", Argv: []string{"check"}, CWD: ".", UnobservedDirs: []string{"target/a"}}}

	inside := recording(h, []string{"target/b"}, "check")
	inside.Scope.Include = []string{"target/b/x"}
	res, err := h.svc.Run(context.Background(), inside)
	if err != nil {
		t.Fatalf("an input inside an effect-only omission was refused: %v", err)
	}
	want := []string{"target/a", "target/b"}
	if !reflect.DeepEqual(obs.calls, [][]string{want, want}) {
		t.Fatalf("effect observations pruned %q, want the union %q", obs.calls, want)
	}
	for _, w := range scans.waived {
		if !slices.Equal(w, []string{"target/a"}) {
			t.Fatalf("input scans received %q, want only the validation waiver", scans.waived)
		}
	}
	if v := res.Execution.KeyInput.Validation; v == nil || !slices.Equal(v.UnobservedDirs, []string{"target/a"}) {
		t.Fatalf("validation = %+v, want its own directories only", v)
	}
	if !slices.Equal(res.Execution.RecordEffectOmissions.Dirs, []string{"target/b"}) {
		t.Fatalf("omissions = %v", res.Execution.RecordEffectOmissions.Dirs)
	}

	conflict := recording(h, []string{"target/b"}, "check")
	conflict.Scope.Include = []string{"target/a/x"}
	var vc *apprun.ValidationConflictError
	if _, err := h.svc.Run(context.Background(), conflict); !errors.As(err, &vc) {
		t.Fatalf("err = %v, want the validation policy to keep owning its input conflict", err)
	}
}

func TestStoredExplainAssessesAReducedRecordUnderOrdinaryPolicy(t *testing.T) {
	h, obs, _ := newOmissionHarness(t)
	h.runner.onRun = func() { h.writeUnder(t, "target/gen/out.bin", "x") }
	rec, err := h.svc.Run(context.Background(), recording(h, []string{"target/gen"}, "build"))
	if err != nil {
		t.Fatal(err)
	}
	obs.calls = nil
	exp, err := h.svc.Explain(context.Background(), apprun.ExplainRequest{Mode: apprun.ModeLast, Request: h.request()})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range obs.calls {
		if len(w) != 0 {
			t.Fatalf("stored explain reapplied the recording's omission: %q", obs.calls)
		}
	}
	if len(exp.Candidates) == 0 || exp.Candidates[0].Entry.ID != rec.RunID ||
		!slices.Equal(exp.Candidates[0].Entry.RecordEffectOmissions.Dirs, []string{"target/gen"}) {
		t.Fatalf("stored explain lost the historical omission: %+v", exp.Candidates)
	}
	if exp.Outcome == apprun.OutcomeHit {
		t.Fatal("a reduced record was explained as a hit")
	}
}

// assertReasonOnlyRecording checks the one shape every candidate surface gives a stored
// recording with effect omissions: its recorded verdict, its omission facts, and no
// comparison, score, or effect root.
func assertReasonOnlyRecording(t *testing.T, where string, c apprun.RunReuseCandidate, id runcache.RunID) {
	t.Helper()
	if c.Entry.ID != id {
		t.Fatalf("%s: candidate %v, want the recording %v", where, c.Entry.ID, id)
	}
	if c.Reason != runcache.ReasonRecordOnly || c.Entry.RecordEffectOmissions.Empty() {
		t.Fatalf("%s: reason=%v omissions=%v, want the recorded record-only verdict with its omissions", where, c.Reason, c.Entry.RecordEffectOmissions.Dirs)
	}
	if !c.Comparison.Equal() || len(c.Comparison.Codes()) != 0 || len(c.Score.Matched) != 0 || len(c.Score.Different) != 0 {
		t.Fatalf("%s: comparison=%v score=%+v, want an uncomputed comparison", where, c.Comparison.Codes(), c.Score)
	}
	if c.Effect != nil || c.Changed != nil {
		t.Fatalf("%s: effect=%+v changed=%v, want no cross-run effect diagnosis or sample", where, c.Effect, c.Changed)
	}
}

// Both fixtures leave the recording's effect signature incomparable with today's: in
// one it differs only because the omitted subtree has content, in the other it agrees
// because the omitted directory is absent. Neither may become a comparison.
func TestRecordedOmissionIsAReasonOnlyCandidateEverywhere(t *testing.T) {
	for name, populate := range map[string]bool{
		"signatures differ only by the omitted scope": true,
		"signatures agree with the directory absent":  false,
	} {
		t.Run(name, func(t *testing.T) {
			h, _, _ := newOmissionHarness(t)
			h.writeUnder(t, "target/keep.txt", "x")
			if populate {
				h.writeUnder(t, "target/gen/old.bin", "x")
			}
			rec, err := h.svc.Run(context.Background(), recording(h, []string{"target/gen"}, "build"))
			if err != nil {
				t.Fatal(err)
			}

			own, err := h.svc.DiagnoseRun(context.Background(), rec, h.cfg.Run.TTL)
			if err != nil || own.Nearest != nil {
				t.Fatalf("the recording's own inline diagnosis = %+v, %v; want none", own.Nearest, err)
			}

			cmd, err := h.svc.Explain(context.Background(), apprun.ExplainRequest{Mode: apprun.ModeCommand, Request: h.request("build")})
			if err != nil {
				t.Fatal(err)
			}
			if cmd.Outcome != apprun.OutcomeMiss || cmd.Reason != "no-entry-for-key" || len(cmd.Candidates) != 1 {
				t.Fatalf("command explain outcome=%v reason=%q candidates=%d, want a plain no-entry miss", cmd.Outcome, cmd.Reason, len(cmd.Candidates))
			}
			recorded, current := rec.Execution.KeyInput.Effect, cmd.Subject.KeyInput.Effect
			if recorded.Status() != runcache.EffectObserved || current.Status() != runcache.EffectObserved ||
				(recorded.Signature().String() == current.Signature().String()) == populate {
				t.Fatalf("fixture signatures recorded=%v current=%v, want them to %s", recorded.Signature(), current.Signature(), name)
			}
			assertReasonOnlyRecording(t, "command explain", cmd.Candidates[0], rec.RunID)

			stored, err := h.svc.Explain(context.Background(), apprun.ExplainRequest{Mode: apprun.ModeLast, Request: h.request()})
			if err != nil {
				t.Fatal(err)
			}
			if stored.Reason == runcache.ReasonRecordOnly.String() || len(stored.Differences.Codes()) != 0 {
				t.Fatalf("stored explain reason=%q differences=%v, want the historical verdict kept off the current result", stored.Reason, stored.Differences.Codes())
			}
			assertReasonOnlyRecording(t, "stored explain", stored.Candidates[0], rec.RunID)

			near := h.lsRequest()
			near.Near = true
			ls, err := h.svc.Ls(context.Background(), near)
			if err != nil || len(ls.NearMisses) != 1 {
				t.Fatalf("ls --near = %d candidates, %v", len(ls.NearMisses), err)
			}
			assertReasonOnlyRecording(t, "run ls --near", ls.NearMisses[0], rec.RunID)

			ordinary, err := h.svc.Run(context.Background(), h.request("build"))
			if err != nil {
				t.Fatal(err)
			}
			inline, err := h.svc.DiagnoseRun(context.Background(), ordinary, h.cfg.Run.TTL)
			if err != nil || inline.Nearest == nil {
				t.Fatalf("ordinary inline diagnosis = %+v, %v", inline.Nearest, err)
			}
			assertReasonOnlyRecording(t, "ordinary inline", *inline.Nearest, rec.RunID)
		})
	}
}

// Controls: an independent exact entry still decides the current outcome, and a genuine
// ordinary effect change keeps its comparison, reason and root.
func TestOmissionCandidatesLeaveOrdinaryDiagnosesIntact(t *testing.T) {
	t.Run("independent exact hit", func(t *testing.T) {
		h, _, _ := newOmissionHarness(t)
		first, err := h.svc.Run(context.Background(), h.request("build"))
		if err != nil || !first.Written {
			t.Fatalf("ordinary written=%v err=%v", first.Written, err)
		}
		if _, err := h.svc.Run(context.Background(), recording(h, []string{"target/gen"}, "build")); err != nil {
			t.Fatal(err)
		}
		exp, err := h.svc.Explain(context.Background(), apprun.ExplainRequest{Mode: apprun.ModeCommand, Request: h.request("build")})
		if err != nil {
			t.Fatal(err)
		}
		if exp.Outcome != apprun.OutcomeHit || exp.Subject.Exact.Hit == nil || exp.Subject.Exact.Hit.RunID != first.RunID {
			t.Fatalf("outcome=%v exact=%+v, want the independent entry as the exact hit", exp.Outcome, exp.Subject.Exact.Hit)
		}
	})
	t.Run("genuine ordinary effect change", func(t *testing.T) {
		h, _, _ := newOmissionHarness(t)
		h.writeUnder(t, "target/keep.txt", "x")
		first, err := h.svc.Run(context.Background(), h.request("build"))
		if err != nil || !first.Written {
			t.Fatalf("ordinary written=%v err=%v", first.Written, err)
		}
		h.writeUnder(t, "target/new.txt", "x")
		exp, err := h.svc.Explain(context.Background(), apprun.ExplainRequest{Mode: apprun.ModeCommand, Request: h.request("build")})
		if err != nil {
			t.Fatal(err)
		}
		if len(exp.Candidates) != 1 {
			t.Fatalf("candidates = %d", len(exp.Candidates))
		}
		c := exp.Candidates[0]
		if c.Reason != runcache.ReasonEffectStateDiffers || len(c.Score.Matched) == 0 || c.Effect == nil || c.Effect.Root != "target" {
			t.Fatalf("reason=%v score=%+v effect=%+v, want the ordinary effect comparison with its root", c.Reason, c.Score, c.Effect)
		}
	})
}

// Within one rank bucket an uncomputed comparison must not win the "every category
// matched" tie: the older plain recording, which was compared, ranks first even though
// the newer reduced recording would win on recency alone.
func TestReasonOnlyRecordingDoesNotRankAsClosest(t *testing.T) {
	h, _, _ := newOmissionHarness(t)
	plain := h.request("build")
	plain.Policy.Record = true
	older, err := h.svc.Run(context.Background(), plain)
	if err != nil {
		t.Fatal(err)
	}
	h.clock.now = h.clock.now.Add(time.Second)
	newer, err := h.svc.Run(context.Background(), recording(h, []string{"target/gen"}, "build"))
	if err != nil {
		t.Fatal(err)
	}
	exp, err := h.svc.Explain(context.Background(), apprun.ExplainRequest{Mode: apprun.ModeCommand, Request: h.request("build")})
	if err != nil {
		t.Fatal(err)
	}
	if len(exp.Candidates) != 2 || exp.Candidates[0].Entry.ID != older.RunID || exp.Candidates[1].Entry.ID != newer.RunID {
		t.Fatalf("candidates = %v, want the compared recording ahead of the reason-only one", exp.Candidates)
	}
	assertReasonOnlyRecording(t, "ranked second", exp.Candidates[1], newer.RunID)
}

// A granted probe policy leaves stored explain's current identity unassessed. That
// limit concerns the current comparison; it must not erase the recorded verdict of a
// reason-only recording, which was never compared in the first place.
func TestUnassessedStoredExplainKeepsTheRecordedVerdict(t *testing.T) {
	h := newProbeHarness(t, true)
	h.writeUnder(t, "build/keep.txt", "x")
	rec, err := h.svc.Run(context.Background(), recording(h, []string{"build/gen"}, "check"))
	if err != nil {
		t.Fatal(err)
	}
	res, err := h.svc.Explain(context.Background(), apprun.ExplainRequest{Mode: apprun.ModeLast, Request: h.request("check")})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Subject.IdentityUnavailable {
		t.Fatal("the fixture must leave the current identity unassessed, or this test proves nothing")
	}
	assertReasonOnlyRecording(t, "unassessed stored explain", res.Candidates[0], rec.RunID)
}
