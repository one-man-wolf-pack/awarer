package cli

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"awarer/internal/app/checkpointcmd"
	appdiff "awarer/internal/app/diff"
	"awarer/internal/app/logcmd"
	apprestore "awarer/internal/app/restore"
	apprun "awarer/internal/app/run"
	"awarer/internal/app/state"
	"awarer/internal/app/timeline"
	"awarer/internal/domain/checkpoint"
	"awarer/internal/domain/compare"
	domainconfig "awarer/internal/domain/config"
	"awarer/internal/domain/hashing"
	domrestore "awarer/internal/domain/restore"
	"awarer/internal/domain/runcache"
	"awarer/internal/domain/worktree"
	"awarer/internal/infra/difftext"
	"awarer/internal/output"
)

func newTestWriter() (*output.Writer, *bytes.Buffer, *bytes.Buffer) {
	var stdout, stderr bytes.Buffer
	return output.New(&stdout, &stderr), &stdout, &stderr
}

func TestHumanFieldTextSharesCommandEscapeMeaning(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"plain", "src/main.go", "src/main.go"},
		{"ordinary unicode and zwj", "привет/日本語/👨‍👩‍👧.txt", "привет/日本語/👨‍👩‍👧.txt"},
		{"line breaks and tab", "a\nb\rc\td\u2028e\u2029f", `a\nb\rc\td\u2028e\u2029f`},
		{"ansi and c1 controls", "a\x1b[31mred\x7f\u0085z", `a\x1b[31mred\x7f\u0085z`},
		{"explicit bidi controls", "a\u202eb\u2066c\u2069d\u200fe", `a\u202eb\u2066c\u2069d\u200fe`},
		{"invalid utf8", "a\xffb", `a\xffb`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := humanFieldText(tc.in)
			if got != tc.want {
				t.Errorf("humanFieldText(%q) = %q, want %q", tc.in, got, tc.want)
			}
			// Must match commandText's escaping meaning exactly.
			if cmdGot := commandText([]string{tc.in}); cmdGot != got {
				t.Errorf("commandText([%q]) = %q, want parity with humanFieldText = %q", tc.in, cmdGot, got)
			}
		})
	}
}

func TestQuoteHumanFieldDistinguishesQuotesBackslashAndNewline(t *testing.T) {
	// Quotes, literal "\n", actual newline, bidi, and ZWJ must all be distinguishable
	// while ZWJ stays unescaped.
	raw := "say \"hi\" literal\\n real\nline \u202ebidi 👨‍👩‍👧"
	got := quoteHumanField(raw)
	want := `"say \"hi\" literal\\n real\nline \u202ebidi 👨‍👩‍👧"`
	if got != want {
		t.Fatalf("quoteHumanField = %s, want %s", got, want)
	}
	if strings.ContainsAny(got, "\n\r\u202e") {
		t.Errorf("raw control/bidi leaked into quoted output: %q", got)
	}
	if !strings.Contains(got, "👨‍👩‍👧") {
		t.Errorf("non-bidi ZWJ sequence was not preserved: %q", got)
	}
}

func TestChangesRendererEscapesPathsRenameFiltersAndBaseline(t *testing.T) {
	oldP, err := worktree.ParseRelPath("dir/old\nforged\x1b[31m\u202e.txt")
	if err != nil {
		t.Fatalf("ParseRelPath old: %v", err)
	}
	newP, err := worktree.ParseRelPath("dir/new\t\r👨‍👩‍👧.txt")
	if err != nil {
		t.Fatalf("ParseRelPath new: %v", err)
	}
	ren := compare.Change{
		Status:  compare.Renamed,
		OldPath: oldP,
		NewPath: newP,
		OldKind: worktree.KindRegular,
		NewKind: worktree.KindRegular,
		Note:    "note\ninjected",
	}

	line := formatChangeLine(ren)
	if strings.ContainsAny(line, "\n\r\t\x1b\u202e") {
		t.Fatalf("formatChangeLine leaked raw controls/bidi: %q", line)
	}
	wantLine := `R dir/old\nforged\x1b[31m\u202e.txt -> dir/new\t\r👨‍👩‍👧.txt (note\ninjected)`
	if line != wantLine {
		t.Errorf("formatChangeLine =\n%s\nwant:\n%s", line, wantLine)
	}

	// JSON view retains exact unescaped paths and note.
	jv := toChangeView(ren)
	if jv.OldPath != oldP.String() || jv.NewPath != newP.String() || jv.Note != "note\ninjected" {
		t.Errorf("toChangeView altered exact values: %+v", jv)
	}

	// Range header escapes baseline message (with quotes/backslash/newline/ZWJ) and path filters.
	w, stdout, _ := newTestWriter()
	msg := "fix \"q\" \\n\x1b[31m\u202e 👨‍👩‍👧"
	id, err := checkpoint.NewCheckpointID(rand.Reader)
	if err != nil {
		t.Fatalf("NewCheckpointID: %v", err)
	}
	sum := state.StateRangeSummary{
		Left: state.StateEndpoint{
			Kind:          state.KindCheckpoint,
			HasCheckpoint: true,
			CheckpointID:  id,
			RequestedRef:  "latest",
			Message:       msg,
			CreatedAt:     time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		},
		Right:       state.StateEndpoint{Kind: state.KindNow, RequestedRef: "now"},
		PathFilters: []string{oldP.String()},
	}
	renderRangeHeader(w, sum, domainconfig.TimeUTC, baselineGitContext{})
	out := stdout.String()
	if strings.Contains(out, "\x1b") || strings.Contains(out, "\u202e") {
		t.Fatalf("renderRangeHeader leaked raw control/bidi: %q", out)
	}
	if !strings.Contains(out, `baseline: checkpoint `+id.Short()+` "fix \"q\" \\n\x1b[31m\u202e 👨‍👩‍👧"`) {
		t.Errorf("baseline line missing expected escaped message:\n%s", out)
	}
	if !strings.Contains(out, `paths: dir/old\nforged\x1b[31m\u202e.txt`) {
		t.Errorf("paths line missing expected escaped filter:\n%s", out)
	}
}

func TestDiffRendererEscapesHeadersPreservesDevNullHunksAndJSON(t *testing.T) {
	p, err := worktree.ParseRelPath("bad\n+++ forged.go\x1b[31m\u202e.txt")
	if err != nil {
		t.Fatalf("ParseRelPath: %v", err)
	}
	// Hunk content intentionally carries raw CR, TAB, ANSI ESC, and bidi: must stay verbatim.
	newBytes := []byte("line\twith\x1b[32mgreen\u202e\r\n")
	hunks, err := difftext.UnifiedHunks(nil, newBytes, 3)
	if err != nil {
		t.Fatalf("UnifiedHunks: %v", err)
	}
	exactText := difftext.FormatUnified("/dev/null", p.String(), hunks)
	fd := appdiff.FileDiff{
		Change: compare.Change{
			Status:  compare.Added,
			NewPath: p,
			NewKind: worktree.KindRegular,
			Counterpart: compare.Counterpart{
				Side:          compare.SideLeft,
				Qualification: compare.QualOutsideObservation,
			},
		},
		Availability: appdiff.Text,
		Hunks:        hunks,
	}

	w, stdout, _ := newTestWriter()
	renderFileDiff(w, fd)
	out := stdout.String()

	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) < 5 {
		t.Fatalf("unexpected diff output lines (%d):\n%q", len(lines), out)
	}
	wantDiffHeader := `diff bad\n+++ forged.go\x1b[31m\u202e.txt (left: outside observation)`
	if lines[0] != wantDiffHeader {
		t.Errorf("line 0 = %q, want %q", lines[0], wantDiffHeader)
	}
	if lines[1] != "--- /dev/null" {
		t.Errorf("line 1 = %q, want --- /dev/null", lines[1])
	}
	wantPlus := `+++ bad\n+++ forged.go\x1b[31m\u202e.txt`
	if lines[2] != wantPlus {
		t.Errorf("line 2 = %q, want %q", lines[2], wantPlus)
	}
	if !strings.HasPrefix(lines[3], "@@ ") {
		t.Errorf("line 3 = %q, want hunk header", lines[3])
	}
	// Hunk content must be verbatim (not escaped).
	if lines[4] != "+line\twith\x1b[32mgreen\u202e\r" {
		t.Errorf("hunk line 4 = %q, want verbatim content", lines[4])
	}
	// Exact unified text for JSON must stay untouched.
	if gotExact := fd.RenderText(nil); gotExact != exactText {
		t.Errorf("FileDiff.RenderText(nil) = %q, want %q", gotExact, exactText)
	}

	// Non-text diff (symlink target) must escape path and reason while keeping counterpart annotation.
	symFD := appdiff.FileDiff{
		Change: compare.Change{
			Status:  compare.Added,
			NewPath: p,
			NewKind: worktree.KindSymlink,
			Counterpart: compare.Counterpart{
				Side:          compare.SideLeft,
				Qualification: compare.QualUnknown,
			},
		},
		Availability: appdiff.Metadata,
		Reason:       "symlink target:  -> target\n\x1b[31m\u202e",
	}
	w2, stdout2, _ := newTestWriter()
	renderFileDiff(w2, symFD)
	symOut := strings.TrimSuffix(stdout2.String(), "\n")
	if strings.ContainsAny(symOut, "\n\x1b\u202e") {
		t.Fatalf("non-text diff leaked raw control/bidi: %q", symOut)
	}
	wantSym := `A bad\n+++ forged.go\x1b[31m\u202e.txt (symlink target:  -> target\n\x1b[31m\u202e, left: coverage unknown)`
	if symOut != wantSym {
		t.Errorf("non-text diff =\n%s\nwant:\n%s", symOut, wantSym)
	}
}

func TestRestoreRendererEscapesPathsAndMessageKeepsExactJSONAndSelection(t *testing.T) {
	p1, err := worktree.ParseRelPath("dir/a\nb\x1b[31m\u202e.txt")
	if err != nil {
		t.Fatalf("ParseRelPath p1: %v", err)
	}
	sel, err := domrestore.NewPathSelection([]worktree.RelPath{p1})
	if err != nil {
		t.Fatalf("NewPathSelection: %v", err)
	}
	// Build 6 failures (> maxSampledPathsShown) to verify bounded cap + (+1 more).
	failures := make([]domrestore.Failure, 6)
	for i := range failures {
		fp := p1
		if i > 0 {
			fp, err = worktree.ParseRelPath("dir/extra_" + string(rune('a'+i)) + "\u202e.txt")
			if err != nil {
				t.Fatalf("ParseRelPath extra: %v", err)
			}
		}
		failures[i] = domrestore.Failure{
			Path:    fp,
			Kind:    domrestore.OpReplace,
			Reasons: []domrestore.Reason{domrestore.ReasonHashOnlyContent},
		}
	}
	src, err := domrestore.NewSource(domrestore.SourceCheckpoint, "01TESTID", "01TESTID", "latest\nforged")
	if err != nil {
		t.Fatalf("NewSource: %v", err)
	}
	boundary := domrestore.Boundary{PolicyCompatible: true, SourceCoverage: worktree.CoverageRecorded}
	counts := domrestore.Counts{Blocked: len(failures)}
	applyRes, err := domrestore.NewApplyResult(domrestore.ResultInput{
		Source:    src,
		Selection: sel,
		Outcome:   domrestore.OutcomePreview,
		Counts:    counts,
		Boundary:  boundary,
		Remaining: len(failures),
		Reasons:   []domrestore.Reason{domrestore.ReasonHashOnlyContent},
		Failures:  failures,
	})
	if err != nil {
		t.Fatalf("NewApplyResult: %v", err)
	}
	res := apprestore.Result{
		Result:        applyRes,
		SourceMessage: "before \"fix\" \\n\nline2\u202e 👨‍👩‍👧",
	}

	w, stdout, _ := newTestWriter()
	renderRestore(w, res, domainconfig.TimeUTC, newRestoreActions(GlobalOptions{}, "/proj", "/proj", nil, sel))
	out := stdout.String()
	if strings.ContainsAny(out, "\x1b\u202e") {
		t.Fatalf("renderRestore leaked raw control/bidi:\n%q", out)
	}
	if !strings.Contains(out, `        "before \"fix\" \\n\nline2\u202e 👨‍👩‍👧"`) {
		t.Errorf("renderRestore missing escaped SourceMessage:\n%s", out)
	}
	if !strings.Contains(out, `        requested as latest\nforged`) {
		t.Errorf("renderRestore missing escaped Requested:\n%s", out)
	}
	if !strings.Contains(out, `selection: dir/a\nb\x1b[31m\u202e.txt`) {
		t.Errorf("renderRestore missing escaped selection:\n%s", out)
	}
	if !strings.Contains(out, `  dir/a\nb\x1b[31m\u202e.txt: hash-only-content`) {
		t.Errorf("renderRestore missing escaped blocked path:\n%s", out)
	}
	if !strings.Contains(out, "  (+1 more)") {
		t.Errorf("renderRestore did not preserve bounded cap:\n%s", out)
	}

	// JSON output must round-trip exact values.
	jw, jstdout, _ := newTestWriter()
	if err := emitRestoreJSON(jw, res); err != nil {
		t.Fatalf("emitRestoreJSON: %v", err)
	}
	var env struct {
		Data restoreDoc `json:"data"`
	}
	if err := json.Unmarshal(jstdout.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal restore json: %v", err)
	}
	if env.Data.Source.Message != res.SourceMessage {
		t.Errorf("JSON source.message = %q, want %q", env.Data.Source.Message, res.SourceMessage)
	}
	if len(env.Data.Selection.Paths) != 1 || env.Data.Selection.Paths[0] != p1.String() {
		t.Errorf("JSON selection.paths = %q, want [%q]", env.Data.Selection.Paths, p1.String())
	}
	if len(env.Data.Failures) != 6 || env.Data.Failures[0].Path != p1.String() {
		t.Errorf("JSON failures[0].path = %q, want %q", env.Data.Failures[0].Path, p1.String())
	}
}

func TestCheckpointLogAndTimelineRenderersEscapeMessagesAndRestoreSummary(t *testing.T) {
	id, err := checkpoint.NewCheckpointID(rand.Reader)
	if err != nil {
		t.Fatalf("NewCheckpointID: %v", err)
	}
	rawMsg := "line1 \"q\" \\n\t\x1b[31m\u202e 👨‍👩‍👧\nline2\r\u2066end"
	cm, err := checkpoint.ParseCheckpointMessage(rawMsg)
	if err != nil {
		t.Fatalf("ParseCheckpointMessage: %v", err)
	}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	hdr := checkpoint.CheckpointHeader{
		ID:        id,
		CreatedAt: now,
		Message:   cm,
		TrustMode: domainconfig.TrustNormal,
		TreeHash:  hashing.TreeHash{},
	}

	// checkpoint command output
	w, stdout, _ := newTestWriter()
	renderCheckpoint(w, checkpointcmd.Result{Header: hdr})
	if strings.ContainsAny(stdout.String(), "\t\x1b\u202e") {
		t.Fatalf("renderCheckpoint leaked raw controls/bidi: %q", stdout.String())
	}
	if !strings.Contains(stdout.String(), `message:    line1 "q" \n\t\x1b[31m\u202e 👨‍👩‍👧`) {
		t.Errorf("renderCheckpoint output:\n%s", stdout.String())
	}

	// log default, --oneline, and -1 (full multi-line message without shortening)
	lres := logcmd.Result{Total: 1, Entries: []checkpoint.CheckpointHeader{hdr}}
	w1, out1, _ := newTestWriter()
	renderLogHuman(w1, lres, domainconfig.TimeUTC, now, nil)
	if strings.ContainsAny(out1.String(), "\t\x1b\u202e") {
		t.Fatalf("renderLogHuman leaked raw controls/bidi: %q", out1.String())
	}

	w2, out2, _ := newTestWriter()
	renderLogOneline(w2, lres, domainconfig.TimeUTC, now)
	if strings.Count(strings.TrimSuffix(out2.String(), "\n"), "\n") != 0 {
		t.Errorf("renderLogOneline emitted multiple lines: %q", out2.String())
	}
	if strings.ContainsAny(out2.String(), "\t\x1b\u202e") {
		t.Fatalf("renderLogOneline leaked raw controls/bidi: %q", out2.String())
	}

	w3, out3, _ := newTestWriter()
	renderLogDetail(w3, lres, domainconfig.TimeUTC, now)
	if strings.ContainsAny(out3.String(), "\r\t\x1b\u202e\u2066") {
		t.Fatalf("renderLogDetail leaked raw controls/bidi: %q", out3.String())
	}
	// Full message (including line2) must be shown on one message: line without shortening.
	wantDetailMsg := `message:    line1 "q" \n\t\x1b[31m\u202e 👨‍👩‍👧\nline2\r\u2066end`
	if !strings.Contains(out3.String(), wantDetailMsg) {
		t.Errorf("renderLogDetail missing full escaped message:\n%s\nwant:\n%s", out3.String(), wantDetailMsg)
	}

	// log --all timeline: checkpoint message (quoted) + restore recovery summary
	tres := timeline.Result{
		Total: 2,
		Entries: []timeline.TimelineEntry{
			{
				Kind:       timeline.EntryCheckpoint,
				At:         now,
				Ref:        "@-1",
				Checkpoint: &hdr,
			},
			{
				Kind: timeline.EntryRestoreBefore,
				At:   now,
				Ref:  "restore:01RESTORE:before",
				Restore: &timeline.RestoreSummary{
					SourceRef: id.String(),
					Selection: "dir/evil\n\x1b[31m\u202e.txt",
				},
			},
		},
	}
	w4, out4, _ := newTestWriter()
	renderTimelineHuman(w4, tres, domainconfig.TimeUTC, now)
	tl := out4.String()
	if strings.ContainsAny(tl, "\r\t\x1b\u202e") {
		t.Fatalf("renderTimelineHuman leaked raw controls/bidi: %q", tl)
	}
	if lines := strings.Split(strings.TrimSuffix(tl, "\n"), "\n"); len(lines) != 2 {
		t.Fatalf("renderTimelineHuman injected extra lines (%d):\n%s", len(lines), tl)
	}
	if !strings.Contains(tl, `"line1 \"q\" \\n\t\x1b[31m\u202e 👨‍👩‍👧"`) {
		t.Errorf("timeline checkpoint message not quoted/escaped as expected:\n%s", tl)
	}
	if !strings.Contains(tl, `covering dir/evil\n\x1b[31m\u202e.txt`) {
		t.Errorf("timeline restore summary not escaped:\n%s", tl)
	}
}

func TestRunInspectionRenderersEscapeCWDScopeChangedSampleAndValidationDirs(t *testing.T) {
	cwd, err := runcache.NewExecutionCWD("sub/dir\n\x1b[31m\u202e/👨‍👩‍👧")
	if err != nil {
		t.Fatalf("NewExecutionCWD: %v", err)
	}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	id, err := runcache.NewRunID(now.UnixMilli(), rand.Reader)
	if err != nil {
		t.Fatalf("NewRunID: %v", err)
	}
	entry := runcache.RunEntry{
		ID:         id,
		StartedAt:  now,
		FinishedAt: now.Add(time.Second),
		Exit:       runcache.ExitStatus{Kind: runcache.ExitNormal, Code: 0},
		KeyInput: runcache.KeyInput{
			Command:      runcache.Command{Argv: []string{"echo", "ok"}},
			CWD:          cwd,
			TrustMode:    domainconfig.TrustNormal,
			IncludeScope: []string{"src/\n\u202e"},
			Validation: &runcache.ValidationScope{
				Label:          "build",
				UnobservedDirs: []string{"dist/\n\x1b[31m", "out/\u202e", "gen/👨‍👩‍👧", "extra/dir"},
			},
		},
	}

	// run ls row
	lsRow := lsLineStatus(apprun.LsEntry{Entry: entry}, domainconfig.TimeUTC, now, "reusable")
	if strings.ContainsAny(lsRow, "\n\x1b\u202e") {
		t.Fatalf("lsLineStatus leaked raw control/bidi: %q", lsRow)
	}
	if !strings.Contains(lsRow, `cwd=sub/dir\n\x1b[31m\u202e/👨‍👩‍👧`) {
		t.Errorf("lsLineStatus missing escaped cwd: %s", lsRow)
	}

	// run show --meta
	w, stdout, _ := newTestWriter()
	renderShowMeta(w, entry, domainconfig.TimeUTC, now)
	meta := stdout.String()
	if strings.ContainsAny(meta, "\x1b\u202e") {
		t.Fatalf("renderShowMeta leaked raw control/bidi: %q", meta)
	}
	if !strings.Contains(meta, `cwd:       sub/dir\n\x1b[31m\u202e/👨‍👩‍👧`) {
		t.Errorf("renderShowMeta missing escaped cwd:\n%s", meta)
	}
	if !strings.Contains(meta, `scope=src/\n\u202e`) {
		t.Errorf("renderShowMeta missing escaped scope:\n%s", meta)
	}
	if !strings.Contains(meta, `not observed: dist/\n\x1b[31m, out/\u202e, gen/👨‍👩‍👧 (+1 more)`) {
		t.Errorf("renderShowMeta missing escaped/bounded validation dirs:\n%s", meta)
	}

	// changedSampleLines
	sample, err := runcache.NewChangedPathSample([]runcache.ChangedPath{
		{Status: "M", Path: "pkg/a\nb\u202e.go"},
	}, 2)
	if err != nil {
		t.Fatalf("NewChangedPathSample: %v", err)
	}
	sampleLines := changedSampleLines(sample)
	if len(sampleLines) != 1 || strings.ContainsAny(sampleLines[0], "\n\u202e") {
		t.Fatalf("changedSampleLines leaked raw control/bidi: %q", sampleLines)
	}
	if !strings.Contains(sampleLines[0], `M pkg/a\nb\u202e.go (+1 more)`) {
		t.Errorf("changedSampleLines = %q", sampleLines[0])
	}

	// run explain diffLine (cwd difference)
	dLine := diffLine(runcache.Difference{
		Code: runcache.DiffCWDChanged,
		Old:  "old\n\x1b[31m",
		New:  "new\u202e",
	})
	if strings.ContainsAny(dLine, "\n\x1b\u202e") {
		t.Fatalf("diffLine leaked raw control/bidi: %q", dLine)
	}
	if dLine != `cwd changed (old\n\x1b[31m -> new\u202e)` {
		t.Errorf("diffLine = %q", dLine)
	}

	// Inline cache diagnosis (changedInputsLabel + hint suggestion) and near-miss hints
	// must escape path-derived strings in run footer, run ls --near, and run explain.
	hint, ok := runcache.ClassifyGeneratedArtifact("evil\n\x1b[31m\u202e/dist/out.js")
	if !ok {
		t.Fatalf("expected generated artifact hint")
	}
	if lbl := changedInputsLabel(&sample); strings.ContainsAny(lbl, "\n\u202e") || lbl != `pkg/a\nb\u202e.go (+1 more)` {
		t.Errorf("changedInputsLabel = %q", lbl)
	}
	cand := apprun.RunReuseCandidate{
		Entry:   entry,
		Reason:  runcache.ReasonInputTreeDiffers,
		Changed: &sample,
		Hints:   []runcache.AdvisoryHint{hint},
	}
	nearOut := strings.Join(nearLines(cand, domainconfig.TimeUTC, now), "\n")
	if strings.ContainsAny(nearOut, "\x1b\u202e") || !strings.Contains(nearOut, `    hint: evil\n\x1b[31m\u202e/dist/ looks like generated build output.`) {
		t.Errorf("nearLines leaked or missed escaped hint:\n%s", nearOut)
	}
	wDiag, _, errDiag := newTestWriter()
	emitCacheDiagnosis(wDiag, apprun.Result{Status: runcache.CacheMiss}, apprun.RunExecutionSummary{State: apprun.RunStateStored}, apprun.RunInlineDiagnosis{Nearest: &cand})
	diagOut := errDiag.String()
	if strings.ContainsAny(diagOut, "\x1b\u202e") {
		t.Fatalf("emitCacheDiagnosis leaked raw control/bidi: %q", diagOut)
	}
	if !strings.Contains(diagOut, `  changed inputs: pkg/a\nb\u202e.go (+1 more)`) {
		t.Errorf("emitCacheDiagnosis missing escaped changed inputs:\n%s", diagOut)
	}
	if !strings.Contains(diagOut, `  hint: review [run] excludes near evil\n\x1b[31m\u202e/dist/`) {
		t.Errorf("emitCacheDiagnosis missing escaped hint suggestion:\n%s", diagOut)
	}
	wExp, outExp, _ := newTestWriter()
	renderExplain(wExp, apprun.ExplainResult{Outcome: apprun.OutcomeMiss, Candidates: []apprun.RunReuseCandidate{cand}}, domainconfig.Layer(0), true, domainconfig.TimeUTC, now)
	if strings.ContainsAny(outExp.String(), "\x1b\u202e") || !strings.Contains(outExp.String(), `    hint: evil\n\x1b[31m\u202e/dist/ looks like generated build output.`) {
		t.Errorf("renderExplain leaked or missed escaped hint:\n%s", outExp.String())
	}
}
