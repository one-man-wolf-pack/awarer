package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	apprestore "awarer/internal/app/restore"
	domrestore "awarer/internal/domain/restore"
	"awarer/internal/domain/runcache"
	"awarer/internal/domain/worktree"
)

var errRecording = errors.New("injected recording failure")

// recordFailingStore fails every capture session at one recording stage:
// "finalize", "commit" (nothing published), "commit-after-publish" (the real commit
// published, then failure is reported, so the outcome is unconfirmed) or
// "commit-corrupt" (a corrupt-store failure, whose exit 5 must win).
type recordFailingStore struct {
	runcache.Store
	stage string
}

func (s recordFailingStore) Begin(limits runcache.CaptureLimits) (runcache.PendingRun, error) {
	p, err := s.Store.Begin(limits)
	if err != nil {
		return nil, err
	}
	return recordFailingPending{PendingRun: p, stage: s.stage}, nil
}

type recordFailingPending struct {
	runcache.PendingRun
	stage string
}

func (p recordFailingPending) Finalize() (runcache.OutputCapture, runcache.OutputCapture, error) {
	if p.stage == "finalize" {
		return runcache.OutputCapture{}, runcache.OutputCapture{}, errRecording
	}
	return p.PendingRun.Finalize()
}

func (p recordFailingPending) Commit(ctx context.Context, entry runcache.RunEntry, obs runcache.RunObservations) error {
	switch p.stage {
	case "commit":
		_ = p.Discard()
		return errRecording
	case "commit-corrupt":
		_ = p.Discard()
		return fmt.Errorf("%w: %w", runcache.ErrCorruptStore, errRecording)
	case "commit-after-publish":
		if err := p.PendingRun.Commit(ctx, entry, obs); err != nil {
			return err
		}
		return errRecording
	}
	return p.PendingRun.Commit(ctx, entry, obs)
}

// failRunRecording makes every run recording in this test fail at stage. The seam
// is package state, so callers do not run in parallel.
func failRunRecording(t *testing.T, stage string) {
	t.Helper()
	prev := runStores
	runStores = func(s runcache.Store) runcache.Store { return recordFailingStore{Store: s, stage: stage} }
	t.Cleanup(func() { runStores = prev })
}

// sentinelCount is how many times the side-effecting child appended to sentinel.
func sentinelCount(t *testing.T, sentinel string) int {
	t.Helper()
	b, err := os.ReadFile(sentinel)
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(b), "ran\n")
}

// sideEffectChild changes a sentinel once, prints a distinguishable line on each
// stream and exits 7. tag keeps each invocation a distinct command.
func sideEffectChild(t *testing.T, sentinel, tag string) []string {
	return child(t, "append", sentinel, "ran", "out", "child-stdout-"+tag, "err", "child-stderr-"+tag, "exit", "7")
}

// assertDisplay checks what the requested display shows of a completed run on a
// failure path: full exactly once as streamed, tail and summary from the live view,
// none and --json nothing of the child, and stdout bytes never moved to stderr.
func assertDisplay(t *testing.T, mode, tag, stdout, stderr string) {
	t.Helper()
	out, errLine := "child-stdout-"+tag, "child-stderr-"+tag
	switch mode {
	case "full":
		if stdout != out+"\n" || strings.Count(stderr, errLine) != 1 {
			t.Errorf("full: stdout %q, stderr carries %d child line(s):\n%s", stdout, strings.Count(stderr, errLine), stderr)
		}
	case "tail:5":
		if stdout != out+"\n" || !strings.Contains(stderr, "last 1 line(s) of stdout") || !strings.Contains(stderr, errLine) {
			t.Errorf("tail: stdout %q stderr:\n%s", stdout, stderr)
		}
	case "summary":
		if stdout != "" || !strings.Contains(stderr, "summary view:") || !strings.Contains(stderr, out) {
			t.Errorf("summary: stdout %q stderr:\n%s", stdout, stderr)
		}
	case "none", "json":
		if stdout != "" || strings.Contains(stderr, out) || strings.Contains(stderr, errLine) {
			t.Errorf("%s displayed child output: stdout %q stderr:\n%s", mode, stdout, stderr)
		}
	}
	if mode != "summary" && strings.Contains(stderr, out) {
		t.Errorf("%s moved child stdout to stderr:\n%s", mode, stderr)
	}
}

func displayArgs(root, mode string) []string {
	if mode == "json" {
		return runArgs(root, "", "--json")
	}
	return runArgs(root, mode)
}

var displayModes = []string{"full", "tail:5", "summary", "none", "json"}

// TestRecordingFailureAfterTheChildRanKeepsItsOutcome injects a recording failure
// after a side-effecting child exited 7, in every display mode. awa exits 1, names
// the child's actual exit and that no run record is confirmed — never that nothing
// was recorded, even when the record may exist — keeps the requested display, prints
// no footer or inspection promise, and the child ran exactly once per invocation.
func TestRecordingFailureAfterTheChildRanKeepsItsOutcome(t *testing.T) {
	for _, stage := range []string{"finalize", "commit", "commit-after-publish"} {
		t.Run(stage, func(t *testing.T) {
			root := initProject(t)
			sentinel := filepath.Join(t.TempDir(), "sentinel")
			failRunRecording(t, stage)
			for i, mode := range displayModes {
				tag := fmt.Sprintf("%s-%d", stage, i)
				code, stdout, stderr := run(append(displayArgs(root, mode), sideEffectChild(t, sentinel, tag)...)...)
				if code != int(ExitGenericError) {
					t.Fatalf("%s: exit = %d, want awa's 1\nstderr: %s", mode, code, stderr)
				}
				for _, want := range []string{"the command ran and exited 7", "recording did not complete, so no run record is confirmed", errRecording.Error()} {
					if !strings.Contains(stderr, want) {
						t.Errorf("%s: stderr missing %q:\n%s", mode, want, stderr)
					}
				}
				for _, banned := range []string{"nothing was recorded", "awa run: ", "inspect: awa run show", "was recorded"} {
					if strings.Contains(stderr, banned) {
						t.Errorf("%s: stderr claims %q:\n%s", mode, banned, stderr)
					}
				}
				assertDisplay(t, mode, tag, stdout, stderr)
				if n := sentinelCount(t, sentinel); n != i+1 {
					t.Errorf("%s: child executions = %d, want %d (once per invocation, no retry)", mode, n, i+1)
				}
			}
		})
	}
}

// TestRecordingFailureKeepsItsClassificationBesideAReleaseFailure: a corrupt-store
// recording failure keeps its exit 5 when the lock release fails too; both are
// reported with the child's outcome, and the display survives.
func TestRecordingFailureKeepsItsClassificationBesideAReleaseFailure(t *testing.T) {
	root := initProject(t)
	sentinel := filepath.Join(t.TempDir(), "sentinel")
	failRunRecording(t, "commit-corrupt")
	failRunRelease(t, nil)
	for i, mode := range displayModes {
		tag := fmt.Sprintf("release-%d", i)
		code, stdout, stderr := run(append(displayArgs(root, mode), sideEffectChild(t, sentinel, tag)...)...)
		if code != int(ExitStateActionRequired) {
			t.Fatalf("%s: exit = %d, want the primary failure's 5\nstderr: %s", mode, code, stderr)
		}
		for _, want := range []string{"the command ran and exited 7", "no run record is confirmed", "releasing a lock this command held failed", errDisplayRelease.Error(), "awa doctor"} {
			if !strings.Contains(stderr, want) {
				t.Errorf("%s: stderr missing %q:\n%s", mode, want, stderr)
			}
		}
		if strings.Contains(stderr, "awa run: ") {
			t.Errorf("%s: ordinary footer on a failed run:\n%s", mode, stderr)
		}
		assertDisplay(t, mode, tag, stdout, stderr)
	}
	if n := sentinelCount(t, sentinel); n != len(displayModes) {
		t.Errorf("child executions = %d, want %d", n, len(displayModes))
	}
}

// TestCaptureDisabledRunStillSaysNothingWasRecorded is the control: with capture
// disabled and only a release failure, nothing was meant to be recorded, so the
// message says exactly that, alongside the child's exit.
func TestCaptureDisabledRunStillSaysNothingWasRecorded(t *testing.T) {
	root := initProject(t)
	if err := os.WriteFile(filepath.Join(root, "awa.toml"), []byte("[run]\ncapture_output = false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	failRunRelease(t, nil)
	code, _, stderr := run(append(runArgs(root, "tail:2"), child(t, "out", "x", "exit", "4")...)...)
	if code != int(ExitGenericError) || !strings.Contains(stderr, "the command ran and exited 4; nothing was recorded") {
		t.Errorf("capture disabled: exit %d stderr:\n%s", code, stderr)
	}
}

// brokenWriter refuses every write; shortStdout accepts one byte less than given
// without an error; halfStdout writes half the first payload, then fails.
type brokenWriter struct{}

var errStdoutBroken = errors.New("stdout broken")

func (brokenWriter) Write([]byte) (int, error) { return 0, errStdoutBroken }

type shortStdout struct{}

func (shortStdout) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return len(p) - 1, nil
}

type halfStdout struct{ wrote bool }

func (h *halfStdout) Write(p []byte) (int, error) {
	if h.wrote {
		return 0, errStdoutBroken
	}
	h.wrote = true
	return len(p) / 2, errStdoutBroken
}

func runTo(stdout io.Writer, args ...string) (int, string) {
	var errBuf bytes.Buffer
	code := Run(context.Background(), args, stdout, &errBuf)
	return code, errBuf.String()
}

type storedRun struct {
	ID       string `json:"id"`
	ExitCode int    `json:"exit_code"`
}

func storedRunLog(t *testing.T, root string) []storedRun {
	t.Helper()
	code, out, errOut := run("run", "log", "--root", root, "--json")
	if code != 0 {
		t.Fatalf("run log exit = %d: %s", code, errOut)
	}
	var doc struct {
		Data []storedRun `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("run log JSON: %v\n%s", err, out)
	}
	return doc.Data
}

// TestUndeliveredRunOutputIsAnAwaFailure fails or short-writes stdout while a child
// that exits 0 runs fresh and then replays from the cache, in full and tail
// displays. Each is awa's exit 1 — never the child's silent 0 with an ordinary footer —
// naming the undelivered output and the run, while the stored record keeps the
// child's own exit and the replay adds no record.
func TestUndeliveredRunOutputIsAnAwaFailure(t *testing.T) {
	for _, tc := range []struct {
		name string
		out  io.Writer
		want string
	}{
		{"failing", brokenWriter{}, errStdoutBroken.Error()},
		{"short", shortStdout{}, io.ErrShortWrite.Error()},
	} {
		for _, mode := range []string{"full", "tail:2"} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				root := initProject(t)
				cmd := childLines(t)
				code, stderr := runTo(tc.out, append(runArgs(root, mode), cmd...)...)
				if code != int(ExitGenericError) {
					t.Fatalf("fresh: exit = %d, want 1\nstderr: %s", code, stderr)
				}
				runs := storedRunLog(t, root)
				if len(runs) != 1 || runs[0].ExitCode != 0 {
					t.Fatalf("stored runs = %+v, want one with the child's exit 0", runs)
				}
				for _, want := range []string{"displaying the command's output failed", tc.want, "the command ran and exited 0", "run " + runs[0].ID + " was recorded"} {
					if !strings.Contains(stderr, want) {
						t.Errorf("fresh: stderr missing %q:\n%s", want, stderr)
					}
				}
				if strings.Contains(stderr, "awa run: ") {
					t.Errorf("fresh: ordinary footer despite the failure:\n%s", stderr)
				}

				code, stderr = runTo(tc.out, append(runArgs(root, mode), cmd...)...)
				if code != int(ExitGenericError) {
					t.Fatalf("replay: exit = %d, want 1\nstderr: %s", code, stderr)
				}
				for _, want := range []string{"displaying the command's output failed", "run " + runs[0].ID + " was replayed from the cache with its recorded exit 0"} {
					if !strings.Contains(stderr, want) {
						t.Errorf("replay: stderr missing %q:\n%s", want, stderr)
					}
				}
				if after := storedRunLog(t, root); len(after) != 1 {
					t.Errorf("replay changed the store: %+v", after)
				}
			})
		}
	}
}

// TestUndeliveredRunDocumentKeepsTheFailureStreamContract: a run document that could
// not be written at all leaves stdout empty and is an ordinary awa failure, while
// one that broke off part-way is marked partial; both name the completed run.
func TestUndeliveredRunDocumentKeepsTheFailureStreamContract(t *testing.T) {
	root := initProject(t)
	for _, tc := range []struct {
		name    string
		out     io.Writer
		partial bool
	}{
		{"before the first byte", brokenWriter{}, false},
		{"part-way", &halfStdout{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, stderr := runTo(tc.out, append(runArgs(root, "", "--json"), child(t, "echo", tc.name)...)...)
			if code != int(ExitGenericError) {
				t.Fatalf("exit = %d, want 1\nstderr: %s", code, stderr)
			}
			for _, want := range []string{"writing the run document failed", "the command ran and exited 0", "was recorded"} {
				if !strings.Contains(stderr, want) {
					t.Errorf("stderr missing %q:\n%s", want, stderr)
				}
			}
			if got := strings.Contains(stderr, "awa: partial output: "); got != tc.partial {
				t.Errorf("partial output marked = %v, want %v:\n%s", got, tc.partial, stderr)
			}
		})
	}
}

// TestUndeliveredCheckpointReportNamesThePublishedCheckpoint: a checkpoint whose
// report cannot be written is still published, exactly once, and the failure names it.
func TestUndeliveredCheckpointReportNamesThePublishedCheckpoint(t *testing.T) {
	for _, tc := range []struct {
		name, what string
		out        io.Writer
		json       bool
		partial    bool
	}{
		{"human", "writing the checkpoint report failed", brokenWriter{}, false, false},
		{"json", "writing the checkpoint document failed", brokenWriter{}, true, false},
		{"json partial", "writing the checkpoint document failed", &halfStdout{}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := initProject(t)
			args := []string{"checkpoint", "--root", root, "-m", "delivery"}
			if tc.json {
				args = append(args, "--json")
			}
			code, stderr := runTo(tc.out, args...)
			if code != int(ExitGenericError) {
				t.Fatalf("exit = %d, want 1\nstderr: %s", code, stderr)
			}
			_, stdout, _ := run("log", "--root", root, "--json")
			var doc struct {
				Checkpoints []struct {
					ID string `json:"id"`
				} `json:"checkpoints"`
			}
			decodeEnvelope(t, stdout, &doc)
			if len(doc.Checkpoints) != 1 {
				t.Fatalf("checkpoints = %+v, want exactly the one created", doc.Checkpoints)
			}
			for _, want := range []string{tc.what, "checkpoint " + doc.Checkpoints[0].ID + " was published"} {
				if !strings.Contains(stderr, want) {
					t.Errorf("stderr missing %q:\n%s", want, stderr)
				}
			}
			if got := strings.Contains(stderr, "partial output: "); got != tc.partial {
				t.Errorf("partial output marked = %v, want %v:\n%s", got, tc.partial, stderr)
			}
		})
	}
}

var recoveryRef = regexp.MustCompile(`restore:[0-9a-z]+:before`)

// TestUndeliveredRestoreReportNamesTheAppliedChange applies a restore to a real
// test-owned project with a broken stdout. The file is restored once, the failure
// names the applied operation and the recovery observation, and that observation is
// a usable reference — the restore was not rolled back and need not be repeated.
func TestUndeliveredRestoreReportNamesTheAppliedChange(t *testing.T) {
	for _, jsonMode := range []bool{false, true} {
		t.Run(fmt.Sprintf("json=%v", jsonMode), func(t *testing.T) {
			root := initProject(t)
			file := filepath.Join(root, "a.txt")
			if err := os.WriteFile(file, []byte("v1\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			code, out, errOut := run("checkpoint", "--root", root, "--json")
			if code != 0 {
				t.Fatalf("checkpoint exit = %d: %s", code, errOut)
			}
			var cp struct {
				ID string `json:"id"`
			}
			decodeEnvelope(t, out, &cp)
			if err := os.WriteFile(file, []byte("v2\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			args := []string{"restore", "--root", root, "--apply", cp.ID, "--", file}
			if jsonMode {
				args = []string{"restore", "--root", root, "--json", "--apply", cp.ID, "--", file}
			}
			code, stderr := runTo(brokenWriter{}, args...)
			if code != int(ExitGenericError) {
				t.Fatalf("exit = %d, want 1\nstderr: %s", code, stderr)
			}
			if b, err := os.ReadFile(file); err != nil || string(b) != "v1\n" {
				t.Fatalf("a.txt = %q, %v; want the restored content", b, err)
			}
			for _, want := range []string{"failed: " + errStdoutBroken.Error(), "restore applied 1 operation(s) to the worktree", "records the prior state"} {
				if !strings.Contains(stderr, want) {
					t.Errorf("stderr missing %q:\n%s", want, stderr)
				}
			}
			ref := recoveryRef.FindString(stderr)
			if ref == "" {
				t.Fatalf("no recovery reference named:\n%s", stderr)
			}
			if code, _, errOut := run("changes", "--root", root, ref+"..now"); code != 0 {
				t.Errorf("recovery reference %s is not usable: exit %d %s", ref, code, errOut)
			}
		})
	}
}

// TestUndeliveredPartialRestoreReportKeepsThePartialFacts: a partial restore whose
// report could not be delivered keeps its own failure message and exit, and adds the
// applied change and the delivery failure rather than replacing them.
func TestUndeliveredPartialRestoreReportKeepsThePartialFacts(t *testing.T) {
	src, err := domrestore.NewSource(domrestore.SourceCheckpoint, "gmqd3dbpvs42abcd", "gmqd3dbpvs42abcd", "latest")
	if err != nil {
		t.Fatal(err)
	}
	rel, err := worktree.ParseRelPath("src/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	sel, err := domrestore.NewPathSelection([]worktree.RelPath{rel})
	if err != nil {
		t.Fatal(err)
	}
	op, err := domrestore.NewOperationID(1_700_000_000_000_000_000, strings.NewReader("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := domrestore.NewApplyResult(domrestore.ResultInput{
		Source: src, Selection: sel, Outcome: domrestore.OutcomePartial, Completed: 1, Remaining: 1, Recovery: op,
		Reasons: []domrestore.Reason{domrestore.ReasonIOFailure},
	})
	if err != nil {
		t.Fatal(err)
	}
	res := apprestore.Result{Result: r, RecoveryRef: "restore:" + op.String() + ":before"}
	got := classifyRestoreDelivery(res, outputFailure("writing the restore report", errStdoutBroken, false))
	var coded *codedError
	if !errors.As(got, &coded) || coded.Code() != ExitGenericError {
		t.Fatalf("partial restore with undelivered report = %v, want exit 1", got)
	}
	for _, want := range []string{"restore applied 1 of 2 operation(s) and stopped", "restore applied 1 operation(s) to the worktree", res.RecoveryRef, "writing the restore report failed: " + errStdoutBroken.Error()} {
		if !strings.Contains(coded.Error(), want) {
			t.Errorf("message %q missing %q", coded.Error(), want)
		}
	}
	if !strings.HasPrefix(coded.Error(), "restore applied 1 of 2") {
		t.Errorf("message %q does not lead with the partial outcome", coded.Error())
	}
}

// outcomeLosingRunner really runs the child, so its output streams and its start
// happens, then reports what an OS wait that established no process state reports:
// only the start, with ErrOutcomeUnavailable.
type outcomeLosingRunner struct{ inner runcache.Runner }

func (r outcomeLosingRunner) Run(ctx context.Context, spec runcache.RunSpec) (runcache.RunResult, error) {
	res, err := r.inner.Run(ctx, spec)
	if err != nil {
		return res, err
	}
	return runcache.RunResult{StartedAt: res.StartedAt}, fmt.Errorf("%w: waiting for command: wait: no child processes", runcache.ErrOutcomeUnavailable)
}

// TestUnavailableOutcomeKeepsTheStartAndTheDisplay: a child that started and wrote
// its streams, but whose outcome the wait could not establish, fails as awa's 1 in
// every display mode. The requested display survives (full once, none silent), the
// diagnostic says the command started with an unknown outcome — no exit, completion,
// record or "did not run" — and --json writes no document. A genuine start failure
// is reported differently: nothing started.
func TestUnavailableOutcomeKeepsTheStartAndTheDisplay(t *testing.T) {
	root := initProject(t)
	sentinel := filepath.Join(t.TempDir(), "sentinel")
	prev := runRunners
	runRunners = func(r runcache.Runner) runcache.Runner { return outcomeLosingRunner{inner: r} }
	t.Cleanup(func() { runRunners = prev })

	for i, mode := range displayModes {
		tag := fmt.Sprintf("unknown-%d", i)
		code, stdout, stderr := run(append(displayArgs(root, mode), sideEffectChild(t, sentinel, tag)...)...)
		if code != int(ExitGenericError) {
			t.Fatalf("%s: exit = %d, want awa's 1\nstderr: %s", mode, code, stderr)
		}
		for _, want := range []string{"the command started, but its exit and completion are unknown", "outcome is unavailable", "no run record is confirmed"} {
			if !strings.Contains(stderr, want) {
				t.Errorf("%s: stderr missing %q:\n%s", mode, want, stderr)
			}
		}
		for _, banned := range []string{"exited", "the command ran", "was recorded", "nothing was recorded", "failed to start", "awa run: ", "inspect: awa run show"} {
			if strings.Contains(stderr, banned) {
				t.Errorf("%s: stderr asserts %q:\n%s", mode, banned, stderr)
			}
		}
		assertDisplay(t, mode, tag, stdout, stderr)
		if n := sentinelCount(t, sentinel); n != i+1 {
			t.Errorf("%s: child executions = %d, want %d", mode, n, i+1)
		}
	}
	if runs := storedRunLog(t, root); len(runs) != 0 {
		t.Errorf("an unknown outcome was recorded: %+v", runs)
	}

	code, _, stderr := run(append(runArgs(root, "tail:5"), filepath.Join(t.TempDir(), "no-such-command"))...)
	if code != int(ExitGenericError) || !strings.Contains(stderr, "failed to start") || strings.Contains(stderr, "started, but") {
		t.Errorf("start failure: exit %d stderr:\n%s", code, stderr)
	}
}

// TestUndeliveredOutputOfAFailingChildIsStillReported: when the child exits nonzero,
// os/exec's Wait reports that exit and drops the output copy error, so the failed
// delivery is known only from the sink itself. It is still awa's 1, naming the
// child's 7 and the run that keeps it.
func TestUndeliveredOutputOfAFailingChildIsStillReported(t *testing.T) {
	root := initProject(t)
	sentinel := filepath.Join(t.TempDir(), "sentinel")
	code, stderr := runTo(brokenWriter{}, append(runArgs(root, ""), sideEffectChild(t, sentinel, "nonzero")...)...)
	if code != int(ExitGenericError) {
		t.Fatalf("exit = %d, want 1 rather than the child's 7\nstderr: %s", code, stderr)
	}
	runs := storedRunLog(t, root)
	if len(runs) != 1 || runs[0].ExitCode != 7 {
		t.Fatalf("stored runs = %+v, want one keeping the child's 7", runs)
	}
	for _, want := range []string{"displaying the command's output failed", errStdoutBroken.Error(), "the command ran and exited 7", "run " + runs[0].ID + " was recorded"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr missing %q:\n%s", want, stderr)
		}
	}
}

// replayReadFailingStore serves a hit normally — its payload verification reads
// stderr through the first open — and fails every later read of stored stderr, so
// the replay itself cannot read it.
type replayReadFailingStore struct {
	runcache.Store
	opens *int
}

var errReplayRead = fmt.Errorf("%w: injected replay read failure", runcache.ErrCorruptStore)

func (s replayReadFailingStore) OpenStderr(id runcache.RunID) (io.ReadCloser, error) {
	r, err := s.Store.OpenStderr(id)
	if err != nil {
		return nil, err
	}
	if *s.opens++; *s.opens == 1 {
		return r, nil
	}
	return failingReader{r}, nil
}

type failingReader struct{ io.ReadCloser }

func (failingReader) Read([]byte) (int, error) { return 0, errReplayRead }

// TestReplaySourceFailureSurvivesAnUndeliveredDisplay: a replay whose stored stderr
// cannot be read keeps the store failure's exit 5 whether or not stdout also refused
// the replayed bytes; with both, both causes are named and the failed replay is not
// reported as done.
func TestReplaySourceFailureSurvivesAnUndeliveredDisplay(t *testing.T) {
	root := initProject(t)
	cmd := childLines(t)
	if code, _, stderr := run(append(runArgs(root, ""), cmd...)...); code != 0 {
		t.Fatalf("seed run: exit %d\n%s", code, stderr)
	}
	prev := runStores
	t.Cleanup(func() { runStores = prev })

	for _, c := range []struct {
		name     string
		stdout   io.Writer
		delivery bool
	}{
		{"source only", &bytes.Buffer{}, false},
		{"source and delivery", brokenWriter{}, true},
	} {
		opens := 0
		runStores = func(s runcache.Store) runcache.Store { return replayReadFailingStore{Store: s, opens: &opens} }
		code, stderr := runTo(c.stdout, append(runArgs(root, ""), cmd...)...)
		if code != int(ExitStateActionRequired) {
			t.Errorf("%s: exit = %d, want the corrupt store's 5\nstderr: %s", c.name, code, stderr)
		}
		if !strings.Contains(stderr, errReplayRead.Error()) {
			t.Errorf("%s: stderr lost the source failure:\n%s", c.name, stderr)
		}
		if got := strings.Contains(stderr, "displaying the command's output failed: "+errStdoutBroken.Error()); got != c.delivery {
			t.Errorf("%s: delivery failure named = %v, want %v:\n%s", c.name, got, c.delivery, stderr)
		}
		if strings.Contains(stderr, "was replayed from the cache") {
			t.Errorf("%s: a failed replay is reported as done:\n%s", c.name, stderr)
		}
	}
}
