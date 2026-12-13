package cli

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	apprestore "awarer/internal/app/restore"
	domainconfig "awarer/internal/domain/config"
	domrestore "awarer/internal/domain/restore"
	"awarer/internal/domain/worktree"
)

func actionSelection(t *testing.T, paths ...string) domrestore.Selection {
	t.Helper()
	if len(paths) == 0 {
		return domrestore.NewAllSelection()
	}
	rps := make([]worktree.RelPath, len(paths))
	for i, p := range paths {
		rp, err := worktree.ParseRelPath(p)
		if err != nil {
			t.Fatalf("ParseRelPath(%q): %v", p, err)
		}
		rps[i] = rp
	}
	sel, err := domrestore.NewPathSelection(rps)
	if err != nil {
		t.Fatalf("NewPathSelection: %v", err)
	}
	return sel
}

// testRoot is an absolute project root on any host.
func testRoot(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "proj")
}

func TestRestoreActionsKeepAllAndNeverPassItToTheComparison(t *testing.T) {
	root := testRoot(t)
	a := newRestoreActions(GlobalOptions{}, root, root, nil, actionSelection(t))
	if got, want := a.restore("CKPT"), "awa restore --apply --all CKPT"; got != want {
		t.Errorf("apply = %q, want %q", got, want)
	}
	if got, want := a.restore("restore:OP:before"), "awa restore --apply --all restore:OP:before"; got != want {
		t.Errorf("undo = %q, want %q", got, want)
	}
	if got, want := a.inspect("CKPT"), "awa changes CKPT..now"; got != want {
		t.Errorf("inspect = %q, want %q", got, want)
	}
	if !a.inspectable(domrestore.Boundary{}) || a.inspectable(domrestore.Boundary{ScopeBounded: true}) {
		t.Error("an --all comparison must be offered for a whole-scope source and withheld for a recovery observation")
	}
	paths := newRestoreActions(GlobalOptions{}, root, root, nil, actionSelection(t, "a.txt"))
	if !paths.inspectable(domrestore.Boundary{ScopeBounded: true}) {
		t.Error("a path selection over a recovery observation is still a bounded comparison")
	}
}

// TestRestoreActionsWriteOperandsFromTheInvocationDirectory pins the operand rendering
// from a subdirectory with two paths whose project-relative text would select a
// different, existing-looking path there: "sub/a.txt" typed in sub/ means sub/sub/a.txt.
func TestRestoreActionsWriteOperandsFromTheInvocationDirectory(t *testing.T) {
	root := testRoot(t)
	sub := filepath.Join(root, "sub")
	sel := actionSelection(t, "other/b.txt", "sub/a.txt")

	a := newRestoreActions(GlobalOptions{}, root, sub, nil, sel)
	if got, want := a.restore("CKPT"), "awa restore --apply CKPT -- ../other/b.txt a.txt"; got != want {
		t.Errorf("apply from sub/ = %q, want %q", got, want)
	}
	if got, want := a.inspect("CKPT"), "awa changes CKPT..now -- ../other/b.txt a.txt"; got != want {
		t.Errorf("inspect from sub/ = %q, want %q", got, want)
	}
	// Each rendered operand reads back, from that directory, as the selected path.
	for i, op := range []string{"../other/b.txt", "a.txt"} {
		back, _, err := normalizePathOperand(root, sub, op)
		if err != nil || !back.Equal(sel.Paths()[i]) {
			t.Errorf("operand %q reads back as %v (%v), want %v", op, back, err, sel.Paths()[i])
		}
	}

	fromRoot := newRestoreActions(GlobalOptions{}, root, root, nil, sel)
	if got, want := fromRoot.restore("CKPT"), "awa restore --apply CKPT -- other/b.txt sub/a.txt"; got != want {
		t.Errorf("apply from the root = %q, want %q", got, want)
	}

	outside := filepath.Join(filepath.Dir(root), "elsewhere")
	abs := newRestoreActions(GlobalOptions{}, root, outside, nil, actionSelection(t, "sub/a.txt"))
	want := "awa restore --apply CKPT -- " + shellOperand(filepath.ToSlash(filepath.Join(root, "sub", "a.txt")))
	if got := abs.restore("CKPT"); got != want {
		t.Errorf("apply from outside the project = %q, want %q", got, want)
	}
}

func TestRestoreActionsCarryProjectAndObservationOverrides(t *testing.T) {
	root := testRoot(t)
	opts := GlobalOptions{Root: "../my proj", Config: "alt.toml", TrustMode: TrustStrict, JSON: true}
	opts.mark(capRoot)
	opts.mark(capConfig)
	opts.mark(capTrustMode)
	opts.mark(capJSON)
	// The POSIX rendering, explicitly: Windows has its own rule, pinned below.
	a := buildRestoreActions(false, opts, root, root, nil, actionSelection(t))
	const g = " --root '../my proj' --config alt.toml --trust-mode strict"
	for _, tc := range []struct{ got, want string }{
		{a.restore("CKPT"), "awa restore" + g + " --apply --all CKPT"},
		{a.inspect("CKPT"), "awa changes" + g + " CKPT..now"},
		{a.checkpoint(), "awa checkpoint" + g + ` -m "before restore"`},
	} {
		if tc.got != tc.want {
			t.Errorf("got %q, want %q", tc.got, tc.want)
		}
		if strings.Contains(tc.got, "--json") {
			t.Errorf("%q repeats an output flag", tc.got)
		}
	}
	// A trust mode left at its default is not an override and is not invented.
	plain := buildRestoreActions(false, GlobalOptions{TrustMode: TrustFast}, root, root, nil, actionSelection(t))
	if got := plain.restore("CKPT"); got != "awa restore --apply --all CKPT" {
		t.Errorf("apply without overrides = %q", got)
	}
}

func TestRestoreActionsGiveAnInstructionWhenACommandCannotBePrintedExactly(t *testing.T) {
	root := testRoot(t)
	badOpt := GlobalOptions{Config: "cfg\x1b[31m.toml"}
	badOpt.mark(capConfig)
	cases := []struct {
		name string
		acts restoreActions
	}{
		{"an unprintable path", newRestoreActions(GlobalOptions{}, root, root, nil, actionSelection(t, "a\nb.txt"))},
		{"an unprintable option", newRestoreActions(badOpt, root, root, nil, actionSelection(t))},
		{"an unknown directory", newRestoreActions(GlobalOptions{}, root, "", errors.New("gone"), actionSelection(t, "a.txt"))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, line := range []string{tc.acts.restore("CKPT"), tc.acts.inspect("CKPT")} {
				if !strings.HasPrefix(line, "not printed as a command (") || !strings.Contains(line, "CKPT") {
					t.Errorf("line = %q, want an instruction naming the immutable source", line)
				}
				if strings.Contains(line, "awa restore --apply") || strings.ContainsAny(line, "\n\x1b") {
					t.Errorf("line = %q carries a command or raw control text", line)
				}
			}
		})
	}
	if cp := cases[1].acts.checkpoint(); cp != "" {
		t.Errorf("checkpoint suggestion = %q, want none when an override cannot be printed", cp)
	}
}

// TestRestorePreviewOffersInspectionBeforeApplyAndDisclosesDeletion renders a preview
// and checks the order and labelling of its follow-ups.
func TestRestorePreviewOffersInspectionBeforeApplyAndDisclosesDeletion(t *testing.T) {
	root := testRoot(t)
	sel := actionSelection(t)
	src, err := domrestore.NewSource(domrestore.SourceCheckpoint, "CKPT", "CKPT", "latest")
	if err != nil {
		t.Fatal(err)
	}
	render := func(counts domrestore.Counts, failures []domrestore.Failure, reasons []domrestore.Reason) (string, string) {
		t.Helper()
		r, err := domrestore.NewApplyResult(domrestore.ResultInput{
			Source: src, Selection: sel, Outcome: domrestore.OutcomePreview, Counts: counts,
			Boundary:  domrestore.Boundary{PolicyCompatible: true, SourceCoverage: worktree.CoverageRecorded},
			Remaining: counts.Mutating() + counts.Unavailable(), Reasons: reasons, Failures: failures,
		})
		if err != nil {
			t.Fatalf("NewApplyResult: %v", err)
		}
		w, stdout, stderr := newTestWriter()
		renderRestore(w, apprestore.Result{Result: r}, domainconfig.TimeUTC, newRestoreActions(GlobalOptions{}, root, root, nil, sel))
		return stdout.String(), stderr.String()
	}

	out, diag := render(domrestore.Counts{Replace: 1, DeleteFile: 2}, nil, nil)
	inspectAt := strings.Index(out, "inspect: awa changes CKPT..now\n")
	applyAt := strings.Index(out, "apply: awa restore --apply --all CKPT\n")
	if inspectAt < 0 || applyAt < 0 || inspectAt > applyAt {
		t.Errorf("want inspect before an --all apply:\n%s", out)
	}
	if strings.Contains(out, "#") {
		t.Errorf("a copyable line carries an inline comment:\n%s", out)
	}
	if !strings.Contains(diag, "note: inspect shows evidence to review") {
		t.Errorf("the inspection is not described as evidence: %q", diag)
	}
	if !strings.Contains(diag, "restore would delete 2 path(s) the source proves absent") {
		t.Errorf("preview does not disclose its deletions: %q", diag)
	}

	p, err := worktree.ParseRelPath("a.txt")
	if err != nil {
		t.Fatal(err)
	}
	blocked := []domrestore.Failure{{Path: p, Kind: domrestore.OpReplace, Reasons: []domrestore.Reason{domrestore.ReasonPathConflict}}}
	out, diag = render(domrestore.Counts{Replace: 1, DeleteFile: 1, Blocked: 1}, blocked, []domrestore.Reason{domrestore.ReasonPathConflict})
	if !strings.Contains(diag, "restore would delete 1 path(s)") || strings.Contains(diag, "will delete") {
		t.Errorf("a refused preview must state its deletions conditionally: %q", diag)
	}
	if strings.Contains(out, "awa restore") {
		t.Errorf("a blocked preview offered an executable restore command:\n%s", out)
	}
	if !strings.Contains(out, "inspect: awa changes CKPT..now") || !strings.Contains(out, "apply: refused while any operation is blocked") {
		t.Errorf("blocked preview lacks inspection or the refusal line:\n%s", out)
	}
}

func TestRestoreConflictNamesItsActualStop(t *testing.T) {
	src, err := domrestore.NewSource(domrestore.SourceCheckpoint, "CKPT", "CKPT", "CKPT")
	if err != nil {
		t.Fatal(err)
	}
	p, err := worktree.ParseRelPath("a.txt")
	if err != nil {
		t.Fatal(err)
	}
	conflict := func(reason domrestore.Reason) error {
		r, err := domrestore.NewApplyResult(domrestore.ResultInput{
			Source: src, Selection: actionSelection(t, "a.txt"), Outcome: domrestore.OutcomeConflict,
			Counts: domrestore.Counts{Create: 1}, Boundary: domrestore.Boundary{PolicyCompatible: true},
			Remaining: 1, Reasons: []domrestore.Reason{reason},
			Failures: []domrestore.Failure{{Path: p, Kind: domrestore.OpCreate, Reasons: []domrestore.Reason{reason}}},
		})
		if err != nil {
			t.Fatalf("NewApplyResult: %v", err)
		}
		return restoreOutcomeExit(r)
	}
	if err := conflict(domrestore.ReasonPreconditionMismatch); err == nil || !strings.Contains(err.Error(), "changed after it was planned") {
		t.Errorf("precondition conflict = %v", err)
	}
	err = conflict(domrestore.ReasonSymlinkAncestor)
	if err == nil || strings.Contains(err.Error(), "changed after") || !strings.Contains(err.Error(), "symlink-ancestor") {
		t.Errorf("symlink-ancestor stop = %v, want it named without a fabricated late change", err)
	}
}

// TestRestoreReferencePageStatesTheSelectionNotAFilter pins the restore page's
// terminator prose while the comparison pages and the published kind stay as they are.
func TestRestoreReferencePageStatesTheSelectionNotAFilter(t *testing.T) {
	bodies := bundleBodies(t, mustBundle(t))
	restorePage := bodies[commandDocPath("restore")]
	if !strings.Contains(restorePage, "are the restore selection") || strings.Contains(restorePage, "narrow the output only") {
		t.Errorf("restore page still describes its operands as an output filter:\n%s", restorePage)
	}
	for _, cmd := range []string{"changes", "diff"} {
		if !strings.Contains(bodies[commandDocPath(cmd)], "narrow the output only") {
			t.Errorf("%s page lost its comparison filter prose", cmd)
		}
	}
	for _, c := range newRouter().commands {
		if c.name == "restore" && c.operands.String() != "path-filter" {
			t.Errorf("restore publishes operand kind %q, want path-filter unchanged", c.operands)
		}
	}
}

// TestRestoreActionsOnWindowsPrintOnlyArgumentsNoShellQuotes covers the Windows rule:
// a command is printed only when every variable argument needs no quoting in cmd or
// PowerShell; otherwise the report gives the instruction, never a POSIX-quoted line.
func TestRestoreActionsOnWindowsPrintOnlyArgumentsNoShellQuotes(t *testing.T) {
	root := testRoot(t)
	sub := filepath.Join(root, "sub")
	opts := GlobalOptions{Root: `C:\work\proj`, TrustMode: TrustStrict}
	opts.mark(capRoot)
	opts.mark(capTrustMode)

	ordinary := buildRestoreActions(true, opts, root, sub, nil, actionSelection(t, "other/b.txt", "sub/a.txt"))
	if got, want := ordinary.restore("CKPT"), `awa restore --root C:\work\proj --trust-mode strict --apply CKPT -- ../other/b.txt a.txt`; got != want {
		t.Errorf("ordinary Windows apply = %q, want %q", got, want)
	}
	if got, want := ordinary.inspect("restore:OP:before"), `awa changes --root C:\work\proj --trust-mode strict restore:OP:before..now -- ../other/b.txt a.txt`; got != want {
		t.Errorf("ordinary Windows inspect = %q, want %q", got, want)
	}

	spacedOpt := GlobalOptions{Root: `C:\my proj`}
	spacedOpt.mark(capRoot)
	for name, acts := range map[string]restoreActions{
		"a path with a space":        buildRestoreActions(true, GlobalOptions{}, root, root, nil, actionSelection(t, "my file.txt")),
		"a path with a percent sign": buildRestoreActions(true, GlobalOptions{}, root, root, nil, actionSelection(t, "%PATH%.txt")),
		"an override with a space":   buildRestoreActions(true, spacedOpt, root, root, nil, actionSelection(t)),
	} {
		for _, line := range []string{acts.restore("CKPT"), acts.inspect("CKPT")} {
			if !strings.HasPrefix(line, "not printed as a command (") || !strings.Contains(line, "--root, --config or trust-mode") {
				t.Errorf("%s: line = %q, want the instruction to keep the selection and overrides", name, line)
			}
			if strings.Contains(line, "'") {
				t.Errorf("%s: line = %q carries POSIX quoting", name, line)
			}
		}
	}

	// A flag-shaped name is spelled dot-relative, which reads back as the same path; a
	// flag-shaped override has no such spelling and yields the instruction.
	flagName := buildRestoreActions(true, GlobalOptions{}, root, sub, nil, actionSelection(t, "sub/-a.txt"))
	if got, want := flagName.restore("CKPT"), "awa restore --apply CKPT -- ./-a.txt"; got != want {
		t.Errorf("flag-shaped Windows operand = %q, want %q", got, want)
	}
	if back, _, err := normalizePathOperand(root, sub, "./-a.txt"); err != nil || back.String() != "sub/-a.txt" {
		t.Errorf("./-a.txt reads back as %v (%v), want sub/-a.txt", back, err)
	}
	flagOpt := GlobalOptions{Config: "-alt.toml"}
	flagOpt.mark(capConfig)
	if got := buildRestoreActions(true, flagOpt, root, root, nil, actionSelection(t)).restore("CKPT"); !strings.HasPrefix(got, "not printed as a command (") {
		t.Errorf("flag-shaped Windows override = %q, want the instruction", got)
	}

	// The Unix "=" quoting does not leak into Windows: "=" is outside the plain set
	// there, so the existing rule yields the instruction, never a quoted word.
	if got := buildRestoreActions(true, GlobalOptions{}, root, root, nil, actionSelection(t, "=true")).restore("CKPT"); !strings.HasPrefix(got, "not printed as a command (") {
		t.Errorf("Windows equals-led operand = %q, want the instruction", got)
	}

	// The same space is an ordinary quoted word on Unix.
	unix := buildRestoreActions(false, GlobalOptions{}, root, root, nil, actionSelection(t, "my file.txt"))
	if got, want := unix.restore("CKPT"), "awa restore --apply CKPT -- 'my file.txt'"; got != want {
		t.Errorf("Unix apply = %q, want %q", got, want)
	}
}

// TestRestoreActionsQuoteALeadingEqualsOnUnix keeps "=name" literal: zsh expands a bare
// leading "=" word to a command's path, for a path operand and an override alike.
func TestRestoreActionsQuoteALeadingEqualsOnUnix(t *testing.T) {
	root := testRoot(t)
	opts := GlobalOptions{Config: "=alt.toml"}
	opts.mark(capConfig)
	a := buildRestoreActions(false, opts, root, root, nil, actionSelection(t, "=true", "a=b.txt"))
	if got, want := a.restore("CKPT"), "awa restore --config '=alt.toml' --apply CKPT -- '=true' a=b.txt"; got != want {
		t.Errorf("apply = %q, want %q", got, want)
	}
}
