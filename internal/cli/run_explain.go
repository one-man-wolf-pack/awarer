package cli

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	apprun "awarer/internal/app/run"
	domainconfig "awarer/internal/domain/config"
	"awarer/internal/domain/runcache"
	"awarer/internal/output"
)

// explainFlags are the parsed flags of "awa run explain": the run-local flags it
// shares with run, plus the mode selectors --last, --from-run, and --to-now.
type explainFlags struct {
	run     runFlags
	last    bool
	fromRun string
	toNow   bool
}

// parseExplainFlags consumes the leading flags of args and returns them with the
// index of the first non-flag token (the start of a short-form command), or
// len(args) when all tokens were flags. It recognizes the explain mode selectors
// and otherwise defers to the shared run-local flag set.
func parseExplainFlags(args []string) (explainFlags, int, error) {
	var ef explainFlags
	i := 0
	for i < len(args) {
		tok := args[i]
		i++
		name, value, hasValue := splitFlag(tok)
		switch name {
		case "--last":
			if err := noValue(name, hasValue); err != nil {
				return explainFlags{}, 0, err
			}
			ef.last = true
			continue
		case "--from-run":
			v, err := requireValue(name, value, hasValue, args, &i)
			if err != nil {
				return explainFlags{}, 0, err
			}
			ef.fromRun = v
			continue
		case "--to-now":
			if err := noValue(name, hasValue); err != nil {
				return explainFlags{}, 0, err
			}
			ef.toNow = true
			continue
		}
		handled, err := applyRunFlag(&ef.run, name, value, hasValue, args, &i)
		if err != nil {
			return explainFlags{}, 0, err
		}
		if handled {
			continue
		}
		if strings.HasPrefix(tok, "-") && tok != "-" {
			return explainFlags{}, 0, usageErrorf("unknown flag %q for run explain; use -- to pass it to the command", tok)
		}
		return ef, i - 1, nil
	}
	return ef, i, nil
}

// explainChildAmbiguity applies the run-explain child-boundary ambiguity check. args
// is inv.args[1:] (the tokens after the "explain" subcommand token) and stop is the
// child command's index within it, so the boundary in inv.args space is 1+stop (the
// dropped "explain" token occupies index 0). It returns the ambiguity error when an
// awa-global flag was stolen from after the child in a short-form "run explain <cmd>",
// or nil when no child token follows. Shared by the execute path and the wrapper-help
// path so the 1+stop convention lives in one place and the two can never disagree.
func explainChildAmbiguity(inv invocation, args []string, stop int) error {
	if stop < len(args) {
		return ambiguousTailGlobal(inv.tail, 1+stop)
	}
	return nil
}

// runRunExplain handles "awa run explain". It computes the same key and
// cacheability decision "awa run" would, but never executes the command or writes
// an entry, and reports how the run cache would behave.
func runRunExplain(w *output.Writer, inv invocation) error {
	args := inv.args[1:] // drop the "explain" token

	flags, stop, err := parseExplainFlags(args)
	if err != nil {
		return err
	}

	var argv []string
	if len(inv.operands) > 0 {
		if stop != len(args) {
			return usageErrorf("unexpected argument %q before --; run-local flags must precede --", args[stop])
		}
		argv = inv.operands
	} else {
		// Short form: reject an awa-global consumed after the wrapped child, matching
		// "awa run". The same check runs on the wrapper-help path, so both share the
		// boundary convention via explainChildAmbiguity.
		if err := explainChildAmbiguity(inv, args, stop); err != nil {
			return err
		}
		argv = args[stop:]
	}
	hasCommand := len(argv) > 0

	// Reject impossible request shapes before doing any work, so an ambiguous
	// invocation never silently picks a mode.
	switch {
	case flags.last && flags.fromRun != "":
		return usageErrorf("--last and --from-run cannot be combined")
	case flags.last && hasCommand:
		return usageErrorf("--last does not take a command")
	case flags.fromRun != "" && hasCommand:
		return usageErrorf("--from-run does not take a command")
	case flags.fromRun != "" && !flags.toNow:
		return usageErrorf("--from-run requires --to-now")
	case flags.toNow && flags.fromRun == "" && !flags.last:
		return usageErrorf("--to-now requires --from-run or --last")
	case flags.run.noCache && flags.run.refresh:
		return usageErrorf("--no-cache and --refresh cannot be combined")
	}

	var mode apprun.ExplainMode
	switch {
	case flags.last:
		mode = apprun.ModeLast
	case flags.fromRun != "":
		mode = apprun.ModeFromRunToNow
	case hasCommand:
		mode = apprun.ModeCommand
	default:
		return usageErrorf("run explain requires a command, --last, or --from-run <id> --to-now")
	}

	if mode != apprun.ModeCommand && hasRunLocalOverrides(flags.run) {
		return usageErrorf("run-local flags are not valid with --last or --from-run")
	}
	if err := validateStdinFlags(flags.run); err != nil {
		return err
	}

	proj, layout, resolved, err := loadProjectConfigFull(inv.options)
	if err != nil {
		return err
	}
	cfg := resolved.Config()
	reqOrigin := resolved.OriginOf("run.required_env")

	// run explain re-observes the command's input state and must reach the same verdict
	// a real run would, so it re-derives the key exactly as the hit path does: reading
	// file content, never standing an indexed hash in for it. No index is wired, because
	// its lookups would be skipped, and none is needed — nothing here writes, so no
	// presence lock is taken either.
	svc, _, err := buildRunService(inv.invCtx(), layout, cfg, indexNone, warnPatterns(w), nil)
	if err != nil {
		return err
	}

	explainReq := apprun.ExplainRequest{Mode: mode}
	switch mode {
	case apprun.ModeCommand:
		cwd, err := os.Getwd()
		if err != nil {
			return genericErrorf("determining current directory: %v", err)
		}
		execCWD, absDir, err := resolveExecCWD(layout.Root(), cwd, flags.run)
		if err != nil {
			return err
		}
		overrides, err := resolveScopeOverrides(layout.Root(), cwd, flags.run)
		if err != nil {
			return err
		}
		stdinMode, ttyAllowed := effectiveStdin(flags.run)
		explainReq.Request = apprun.Request{
			Project:    proj,
			Config:     cfg,
			Argv:       argv,
			CWD:        execCWD,
			AbsDir:     absDir,
			Scope:      overrides,
			StdinMode:  stdinMode,
			TTYAllowed: ttyAllowed,
			Policy: apprun.Policy{
				Refresh:            flags.run.refresh,
				NoCache:            flags.run.noCache,
				NoCacheFailures:    flags.run.noCacheFailures,
				AllowSkippedInputs: flags.run.allowSkipped,
			},
		}
	default:
		explainReq.Request = apprun.Request{Project: proj, Config: cfg}
		explainReq.RunRef = flags.fromRun
	}

	res, err := svc.Explain(inv.invCtx(), explainReq)
	if err != nil {
		return classifyRunError(err)
	}

	if inv.options.JSON {
		if err := w.JSON("run.explain", explainView(res, reqOrigin)); err != nil {
			return genericErrorf("%v", err)
		}
		emitExplainWarnings(w, res.Warnings)
		return nil
	}
	// Human times follow the same [ui].time policy as run ls/log (explain has no
	// --time flag of its own), so the nearest-run line reads consistently with the
	// other review surfaces rather than a bare local RFC3339 stamp.
	td, err := timeDisplayFromFlag("", cfg)
	if err != nil {
		return usageErrorf("%v", err)
	}
	renderExplain(w, res, reqOrigin, mode == apprun.ModeCommand, td, time.Now())
	emitPerformanceNotes(w, res.Performance)
	return nil
}

// --- JSON views ---

type explainSkippedSampleDoc struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type explainSkippedDoc struct {
	Count   int                       `json:"count"`
	Allowed bool                      `json:"allowed"`
	Samples []explainSkippedSampleDoc `json:"samples"`
}

// explainCurrentDoc keeps key and cacheable as non-omitted pointers: while identity
// facts are unacquired, null is the unknown current key, never an empty or partial one.
type explainCurrentDoc struct {
	Assessment    string               `json:"assessment"`
	Key           *string              `json:"key"`
	Cacheable     *bool                `json:"cacheable"`
	Command       []string             `json:"command"`
	CWD           string               `json:"cwd"`
	InputTreeHash string               `json:"input_tree_hash"`
	RunConfigHash string               `json:"run_config_hash"`
	StdinMode     string               `json:"stdin_mode"`
	TTYAllowed    bool                 `json:"tty_allowed"`
	Skipped       explainSkippedDoc    `json:"skipped"`
	Validation    *validationPolicyDoc `json:"validation,omitempty"`
	// EnvironmentRequirement is present only when a [[run.required_env]] declaration
	// selects the invocation: the current check of its names, never their values.
	EnvironmentRequirement *envRequirementDoc `json:"environment_requirement,omitempty"`
}

// envRequirementDoc is the current command environment requirement assessment. State is
// the keyed presence token: "set" (present and nonempty) satisfies the requirement,
// "unset" and "empty" do not. Origin is the config layer the declaration list came from.
type envRequirementDoc struct {
	Declaration int                     `json:"declaration"`
	Origin      string                  `json:"origin"`
	Argv        []string                `json:"argv"`
	CWD         string                  `json:"cwd"`
	Satisfied   bool                    `json:"satisfied"`
	Names       []envRequirementNameDoc `json:"names"`
}

type envRequirementNameDoc struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

func envRequirementView(r *apprun.EnvRequirement, origin domainconfig.Layer) *envRequirementDoc {
	if r == nil {
		return nil
	}
	states := r.Check.States()
	names := make([]envRequirementNameDoc, len(states))
	for i, st := range states {
		names[i] = envRequirementNameDoc{Name: st.Name, State: st.Presence.String()}
	}
	return &envRequirementDoc{Declaration: r.Index, Origin: origin.String(), Argv: r.Argv, CWD: r.CWD, Satisfied: r.Satisfied(), Names: names}
}

// explainExactDoc keeps exists/healthy as non-omitted pointers: null is an unknown
// fact, and folding it into false would claim an absent or unhealthy entry.
type explainExactDoc struct {
	Assessment string `json:"assessment"`
	Exists     *bool  `json:"exists"`
	RunID      string `json:"run_id"`
	Healthy    *bool  `json:"healthy"`
}

type explainDoc struct {
	Outcome     string            `json:"outcome"`
	Reason      string            `json:"reason"`
	Current     explainCurrentDoc `json:"current"`
	ExactMatch  explainExactDoc   `json:"exact_match"`
	Differences []keyDiffDoc      `json:"differences"`
	// Candidates are the nearest non-reusable runs, in the same shape run ls --near
	// emits, so both surfaces decode identically.
	Candidates []nearMissDoc `json:"candidates"`
	Warnings   []string      `json:"warnings"`
	// Diagnostics carries the latency notes for the observation explain performed. It
	// is omitted when nothing crossed the threshold, matching the run payload.
	Diagnostics *perfDiagnosticsDoc `json:"diagnostics,omitempty"`
}

// requirementOrigin is the config layer run.required_env came from; it only labels a
// selected declaration.
func explainView(res apprun.ExplainResult, requirementOrigin domainconfig.Layer) explainDoc {
	ki := res.Subject.KeyInput
	assessment, key, cacheable := "complete", new(res.Subject.Key.String()), new(res.Subject.Cacheable)
	if res.Subject.IdentityUnavailable {
		assessment, key = "identity-unavailable", nil
	}
	if !res.Subject.CacheableKnown() {
		cacheable = nil
	}
	doc := explainDoc{
		Outcome: string(res.Outcome),
		Reason:  res.Reason,
		Current: explainCurrentDoc{
			Assessment:    assessment,
			Key:           key,
			Cacheable:     cacheable,
			Command:       ki.Command.Argv,
			CWD:           ki.CWD.String(),
			InputTreeHash: ki.InputTreeHash.String(),
			RunConfigHash: ki.RunConfigHash.String(),
			StdinMode:     ki.StdinMode.String(),
			TTYAllowed:    ki.TTYAllowed,
			Skipped:       skippedView(res.Subject.Skipped),
			Validation:    validationPolicyView(ki.Validation, nil),

			EnvironmentRequirement: envRequirementView(res.Subject.EnvRequirement, requirementOrigin),
		},
		Diagnostics: perfDiagnosticsView(res.Performance),
		ExactMatch:  exactView(res.Subject.Exact),
		Differences: diffDocs(res.Differences),
		Candidates:  nearMissViews(res.Candidates),
		Warnings:    res.Warnings,
	}
	if doc.Warnings == nil {
		doc.Warnings = []string{}
	}
	return doc
}

func skippedView(s runcache.SkippedSummary) explainSkippedDoc {
	samples := make([]explainSkippedSampleDoc, 0, len(s.Samples))
	for _, sm := range s.Samples {
		samples = append(samples, explainSkippedSampleDoc{Path: sm.Path, Reason: sm.Reason})
	}
	return explainSkippedDoc{Count: s.Count, Allowed: s.Allowed, Samples: samples}
}

func exactView(m apprun.ExactMatch) explainExactDoc {
	switch m.Assessment {
	case apprun.ExactComplete:
		if m.Hit == nil {
			return explainExactDoc{Assessment: "complete", Exists: new(false), Healthy: new(false)}
		}
		return explainExactDoc{Assessment: "complete", Exists: new(true), RunID: m.Hit.RunID.String(), Healthy: new(m.Hit.Healthy)}
	case apprun.ExactHealthUnavailable:
		return explainExactDoc{Assessment: "health-unavailable", Exists: new(true), RunID: m.Hit.RunID.String()}
	case apprun.ExactIdentityUnavailable:
		return explainExactDoc{Assessment: "current-identity-unavailable"}
	default:
		return explainExactDoc{Assessment: "lookup-unavailable"}
	}
}

// --- human output ---

// renderExplain prints a concise, scan-friendly explanation. It never prints raw
// environment values (the comparison already redacts them to markers) and points
// at "awa changes" for path-level detail when the input tree differs. Times use
// the shared FormatTime policy (td/now) so explain matches run ls/log and the
// footer rather than emitting its own local timestamp form.
func renderExplain(w *output.Writer, res apprun.ExplainResult, requirementOrigin domainconfig.Layer, stdinObserved bool, td domainconfig.TimeDisplay, now time.Time) {
	w.Linef("cache:  %s", res.Outcome)
	if res.Reason != "" {
		w.Linef("reason: %s", humanReason(res.Reason))
	}
	if res.Reason == string(runcache.ReasonStdinNotKeyed) || res.Reason == apprun.ReasonTTYNotKeyed {
		if why := stdinNotKeyedReason(res.Subject.KeyInput.StdinMode); why != "" {
			w.Linef("stdin:  %s (%s)", why, stdinSource(stdinObserved))
		}
	}
	if s := res.Subject.Skipped; s.Count > 0 {
		line := fmt.Sprintf("skipped: %d input(s) not read", s.Count)
		if s.Allowed {
			line += "; skipping permitted by --allow-skipped-inputs"
		}
		w.Line(line)
		if sample := skippedSampleText(s); sample != "" {
			w.Line("    " + sample)
		}
	}
	if res.Outcome == apprun.OutcomeRefused {
		w.Line("key:    unavailable (awa run refuses before keying)")
	} else if res.Subject.IdentityUnavailable {
		w.Line("key:    unavailable (identity facts are acquired only by awa run)")
	} else {
		w.Linef("key:    %s", res.Subject.Key.String())
	}
	if v := res.Subject.KeyInput.Validation; v != nil {
		if res.Outcome == apprun.OutcomeHit {
			w.Linef("replay: %s", validationReplayLine(v))
		} else {
			w.Linef("policy: %s", validationPolicyLine(v))
		}
		if line := identityFactsLine(v, nil, false, res.Subject.ProbeAuthorization); line != "" {
			w.Linef("facts:  %s", line)
		}
	}
	renderEnvRequirement(w, res.Subject.EnvRequirement, requirementOrigin)

	switch exact := res.Subject.Exact; {
	case exact.Assessment == apprun.ExactLookupUnavailable:
		w.Line("exact match: unavailable")
	case exact.Assessment == apprun.ExactIdentityUnavailable:
		w.Line("exact match: not looked up (current identity unavailable)")
	case exact.Assessment == apprun.ExactHealthUnavailable:
		w.Linef("exact match: %s (health unavailable)", exact.Hit.RunID.Short())
	case exact.Hit != nil && exact.Hit.Healthy:
		w.Linef("exact match: %s (healthy)", exact.Hit.RunID.Short())
	case exact.Hit != nil:
		w.Linef("exact match: %s (unhealthy)", exact.Hit.RunID.Short())
	}

	if len(res.Candidates) > 0 {
		c := res.Candidates[0]
		w.Line("")
		w.Linef("nearest run: %s  %s  exit=%s", c.Entry.ID.Short(),
			FormatTime(td, c.Entry.StartedAt, now), exitLabel(c.Entry.Exit))
		if same := displayCategories(c.Score.Matched); same != "" {
			w.Linef("same:    %s", same)
		}
		if changed := displayCategories(c.Score.Different); changed != "" {
			w.Linef("changed: %s", changed)
		}
		if v := c.Entry.KeyInput.Validation; v != nil {
			w.Linef("recorded policy: %s", validationPolicyLine(v))
		}
		if o := c.Entry.RecordEffectOmissions; !o.Empty() {
			w.Linef("recorded omission: %s", recordOmissionLine(o.Dirs))
		}
		// The effect detail, the changed-path sample, and the advisory hints are the same
		// review facts run ls --near shows; explain already carries them for the reasons
		// that can have them, so render them here too rather than discard the work.
		if detail := effectDetail(c.Effect); detail != "" {
			w.Linef("effect:  %s", detail)
		}
		if c.Changed != nil {
			for _, line := range changedSampleLines(*c.Changed) {
				w.Line(line)
			}
		}
		for _, h := range c.Hints {
			w.Line("    hint: " + humanFieldText(h.Message))
		}
	}

	if len(res.Differences.Differences) > 0 {
		w.Line("")
		for _, line := range differenceLines(res.Differences) {
			w.Line(line)
		}
		if slices.Contains(res.Differences.Codes(), runcache.DiffInputTreeChanged) {
			w.Line("use `awa changes` for path-level workspace changes")
		}
	}

	emitExplainWarnings(w, res.Warnings)
}

// stdinSource says where explain's stdin mode came from: a command-mode explain
// observes its own stdin, which a later run does not share; --last and --from-run
// restore the stored run's mode.
func stdinSource(observed bool) string {
	if observed {
		return "observed on this explain's own stdin; a later awa run observes its own"
	}
	return "restored from the stored run"
}

// renderEnvRequirement prints the selected command environment requirement beside the
// decision it can settle. A satisfied one is a single line; an unmet one names the
// bounded failing names with their states and the remedy. Values are never shown.
func renderEnvRequirement(w *output.Writer, r *apprun.EnvRequirement, origin domainconfig.Layer) {
	if r == nil {
		return
	}
	decl := fmt.Sprintf("run.required_env[%d] (%s)", r.Index, requirementSource(origin))
	if r.Satisfied() {
		w.Linef("env requirement: %s satisfied (%d name(s) set)", decl, len(r.Check.States()))
		return
	}
	w.Linef("env requirement: %s unmet: %s", decl, r.UnmetSummary(envNameText))
	w.Line("set them in the environment that starts awa; awa run refuses this command until then")
}

func emitExplainWarnings(w *output.Writer, warnings []string) {
	for _, warn := range warnings {
		w.Diagnostic("warning: " + warn)
	}
}

// maxHumanEnvDifferences bounds how many per-variable environment differences human
// output prints. One environment change is one line, and a single legitimate event —
// comparing against evidence recorded before the effective environment was corrected —
// can differ in a dozen variables at once. Printing all of them buries the reason the
// reader came for. The bound is presentation only: the comparison itself and the JSON
// surface keep every typed difference, so no cache decision depends on it.
const maxHumanEnvDifferences = 6

// differenceLines renders a key comparison for human output: the primary actionable
// reason first, then the remaining differences in their deterministic field order, with
// the per-variable environment detail bounded and its omission stated.
//
// Leading with the primary reason matters because the field order is not the order of
// usefulness. A comparison can differ in the input tree and in ten environment
// variables at once, and the reader needs the one that explains the decision before the
// detail that merely accompanies it.
func differenceLines(cmp runcache.KeyComparison) []string {
	primary := cmp.PrimaryReason()
	ordered := make([]runcache.Difference, 0, len(cmp.Differences))
	for _, d := range cmp.Differences {
		if d.Code == primary {
			ordered = append(ordered, d)
		}
	}
	for _, d := range cmp.Differences {
		if d.Code != primary {
			ordered = append(ordered, d)
		}
	}

	out := make([]string, 0, len(ordered)+1)
	shown, omitted, said := 0, 0, false
	// The notice belongs immediately after the environment lines it describes, not at
	// the end of the whole block: the comparison groups environment differences
	// together, so a difference of another kind following them would otherwise separate
	// the count from what was counted.
	flush := func() {
		if omitted > 0 && !said {
			out = append(out, fmt.Sprintf("env: showing %d of %d variable differences (+%d more) — use --json for the complete set",
				shown, shown+omitted, omitted))
			said = true
		}
	}
	for _, d := range ordered {
		if d.Code != runcache.DiffEnvChanged {
			flush()
			out = append(out, diffLine(d))
			continue
		}
		if shown >= maxHumanEnvDifferences {
			omitted++
			continue
		}
		shown++
		out = append(out, diffLine(d))
	}
	flush()
	return out
}

// diffLine renders one difference for human output, keeping environment changes to
// the variable name and a non-secret marker.
//
// A reserved name is labelled as awa-injected. Without that label the line reads as if
// the caller's environment or the allowlist had changed, which for a fact awa states
// itself would be false — and it is the difference a user cannot act on, so saying who
// put it there is the whole point.
func diffLine(d runcache.Difference) string {
	if d.Code == runcache.DiffEnvChanged {
		name := d.EnvName
		if domainconfig.IsReservedEnvName(name) {
			name += " (awa-injected)"
		}
		return "env " + humanFieldText(name) + " " + string(d.EnvChange) + " (" + humanFieldText(d.Old) + " -> " + humanFieldText(d.New) + ")"
	}
	return humanReason(string(d.Code)) + " (" + humanFieldText(d.Old) + " -> " + humanFieldText(d.New) + ")"
}

// humanReason renders a stable reason/difference token as a readable phrase.
func humanReason(token string) string {
	return strings.ReplaceAll(token, "-", " ")
}

// humanCategorySet is the high-signal subset of score categories shown in the
// human same/changed lines, keeping them concise: the low-signal policy/identity
// categories (trust, stdin, tty, skipped) are omitted from the summary but still
// appear in the differences detail and the JSON score.
var humanCategorySet = map[string]bool{
	"command": true, "executable": true, "cwd": true, "config": true,
	"scope": true, "env": true, "platform": true, "input_tree": true,
}

// displayCategories renders the high-signal categories of a score line, humanized
// (e.g. "input_tree" -> "input tree"). It returns "" when none apply.
func displayCategories(categories []string) string {
	var out []string
	for _, c := range categories {
		if humanCategorySet[c] {
			out = append(out, strings.ReplaceAll(c, "_", " "))
		}
	}
	return strings.Join(out, ", ")
}
