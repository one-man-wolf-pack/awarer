package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"awarer/internal/app"
	"awarer/internal/app/effectobserve"
	"awarer/internal/app/lockrelease"
	apprun "awarer/internal/app/run"
	"awarer/internal/app/scanner"
	domainconfig "awarer/internal/domain/config"
	"awarer/internal/domain/paths"
	"awarer/internal/domain/pattern"
	"awarer/internal/domain/runcache"
	"awarer/internal/domain/worktree"
	"awarer/internal/infra/blake3hash"
	"awarer/internal/infra/effectfs"
	"awarer/internal/infra/lockfile"
	"awarer/internal/infra/probegrants"
	"awarer/internal/infra/process"
	"awarer/internal/infra/runstore"
	"awarer/internal/infra/sqliteindex"
	"awarer/internal/infra/worktreefs"
	"awarer/internal/output"
	"awarer/internal/output/inspect"
)

// runCmdHelp is the command-specific help for "awa run", shared by the registry
// entry and the wrapper-help path (awa run --help) so they cannot drift.
var runCmdHelp = commandHelp{
	usage: []string{"run [run flags] -- <command> [args...]", "run <subcommand> [flags]   (ls, log, show, rm, explain, audit)"},
	long:  "Run a command through the deterministic run cache: a cache hit replays stored stdout/stderr/exit; a miss executes, observes, and (policy permitting) records a reusable entry. Prefer the explicit -- form so awa flags never mix with the wrapped command's flags.",
	flags: []flagHelp{
		{"--display <mode>", "terminal display: full|summary|tail:<n>|none", "full"},
		{"--record", "execute and record evidence, never a reusable hit", ""},
		{"--record-skip-effect-dir <path>", "with --record: skip this exact directory's effect observation (repeatable; inputs unchanged)", ""},
		{"--refresh", "ignore any cache hit and write a fresh entry", ""},
		{"--no-cache", "do not read or write the cache", ""},
		{"--no-cache-failures", "do not cache a failing command", ""},
		{"--scope <path>", "replace the run input scope", ""},
		{"--include <path>", "add an input path to the scope", ""},
		{"--exclude <pattern>", "exclude inputs matching a pattern (see: awa help ignores)", ""},
		{"--cwd <path>", "run the command in this directory (inside the root)", ""},
		{"--allow-skipped-inputs", "allow a cache hit when some inputs were skipped", ""},
		{"--allow-tty", "attach the terminal to the child; forces non-cacheable", ""},
		{"--stdin <mode>", "child input: null (no input, EOF); only for commands that need none", ""},
	},
	exitNote: "exit code: awa run returns the wrapped command's own exit code after a hit or a miss. Because that can overlap awa's 1-6 codes, use --json (run.exit_origin) or the run log to tell an awa-origin failure from a child result.",
	examples: []string{"awa run --display tail:200 -- go test ./...", "awa run -- pytest", "awa run ls --near"},
	topic:    "run",
}

// runSubcommands are the reserved "awa run <name>" verbs (ls, log, show, rm,
// explain, audit). It is the single source for dispatch and help, attached to the run
// command's registry entry (see newRouter) so help and the CLI reference read the
// same slice runRun dispatches from.
//
// Only ls and explain honor --trust-mode/--strict: both resolve the run cache
// decision against the current state (ls the reusable-now set, explain the modeled
// hit/miss) through loadProjectConfig, which applies the trust override — exactly
// as "awa run" does. log/show/rm/audit read stored history and never consult the trust
// policy, so they reject it rather than accept-and-ignore it.
var runSubcommands = []subcommand{
	{name: "ls", run: runRunLs, summary: "list reusable runs for the current state", caps: []capability{capRoot, capConfig, capJSON, capTrustMode}, help: commandHelp{
		usage: []string{"run ls [--all] [--near] [-n <count>] [--command <substr>] [--time <mode>]"},
		long:  "List runs reusable for the current project state (a cache-hit candidate now). --all also lists non-reusable runs with reasons; --near adds the nearest near-miss for each.",
		flags: []flagHelp{
			{"--all", "also list non-reusable runs, each with a reason", ""},
			{"--near", "add the nearest near-miss section", ""},
			{"-n, --limit <count>", "show at most <count> entries", ""},
			{"--command <substr>", "keep runs whose full command line, arguments included, contains <substr> (literal, case-sensitive)", ""},
			{"--time <mode>", "time display: relative|utc|local (human only)", "[ui].time"},
		},
		examples: []string{"awa run ls", "awa run ls --near --json", "awa run ls --all --command \"xtask check\""},
		topic:    "run",
	}},
	{name: "log", run: runRunLog, summary: "list recorded runs, newest first", caps: []capability{capRoot, capConfig, capJSON}, help: commandHelp{
		usage: []string{"run log [-n <count>] [--command <substr>] [--time <mode>]"},
		long:  "List recorded runs in chronological order, newest first, including non-reusable and record-only history.",
		flags: []flagHelp{
			{"-n, --limit <count>", "show at most <count> entries", ""},
			{"--command <substr>", "keep runs whose full command line, arguments included, contains <substr> (literal, case-sensitive)", ""},
			{"--time <mode>", "time display: relative|utc|local (human only)", "[ui].time"},
		},
		examples: []string{"awa run log -n 10", "awa run log --command \"xtask check\""},
		topic:    "inspect",
	}},
	{name: "show", run: runRunShow, summary: "show one run's metadata; stored output on request", caps: []capability{capRoot, capConfig, capJSON}, help: commandHelp{
		usage: []string{"run show <id>|--last [--meta|--stdout|--stderr] [--tail <n>] [--grep <re>]"},
		long:  "Show one run's metadata and, on request, its stored output. --stdout/--stderr write one raw stream (pipe-safe); --tail/--grep filter it. Exactly one of an id or --last selects the run.",
		flags: []flagHelp{
			{"--last", "select the most recent readable run", ""},
			{"--meta", "metadata only (no output)", ""},
			{"--stdout", "write the stored stdout stream", ""},
			{"--stderr", "write the stored stderr stream", ""},
			{"--tail <n>", "only the last <n> lines of the selected output", ""},
			{"--grep <re>", "only output lines matching <re>", ""},
			// run show is stored-only and deliberately does not consult [ui].time, so a
			// malformed config layer cannot block evidence inspection. Its default is
			// therefore the built-in one, not the configured preference — naming
			// [ui].time here would promise a configurability this surface does not have.
			{"--time <mode>", "time display: relative|utc|local (human only; [ui].time is not read here)", "relative"},
		},
		examples: []string{"awa run show --last --tail 500", "awa run show <id> --stdout"},
		topic:    "inspect",
	}},
	{name: "rm", run: runRunRm, summary: "delete stored runs by id or filter", caps: []capability{capRoot, capConfig, capJSON}, help: commandHelp{
		usage: []string{"run rm <id>... | (--command <substr> | --older-than <dur>) [--dry-run]"},
		long:  "Delete stored runs, by explicit id(s) or by filter. Ids and filters are mutually exclusive. --command matches anywhere in the recorded command line, arguments included, so it can select more runs than the executable name suggests: pass --dry-run first to see what would be removed.",
		flags: []flagHelp{
			{"--command <substr>", "delete runs whose full command line, arguments included, contains <substr> (literal, case-sensitive)", ""},
			{"--older-than <dur>", "delete runs older than <dur> (e.g. 720h)", ""},
			{"--dry-run", "report what would be removed without deleting", ""},
		},
		examples: []string{"awa run rm --older-than 720h --dry-run", "awa run rm --command \"xtask check\" --dry-run"},
		topic:    "inspect",
	}},
	{name: "audit", run: runRunAudit, summary: "summarize stored reuse reasons of recent runs", caps: []capability{capRoot, capConfig, capJSON}, help: commandHelp{
		usage: []string{"run audit [-n <count>]"},
		long:  "Summarize the primary stored reuse reason of each of the newest retained runs, from their metadata alone: no worktree scan, no output or manifest read. Selected runs whose metadata is corrupt, incompatible, vanished, unreadable, or over the read budget keep their place and are reported, never replaced by older runs. History holds retained executions, not every invocation, so this is not a hit rate, and a run reusable when stored need not be reusable now.",
		flags: []flagHelp{
			{"-n, --limit <count>", fmt.Sprintf("audit the newest <count> runs (at most %d)", apprun.MaxAuditLimit), strconv.Itoa(apprun.DefaultAuditLimit)},
		},
		examples: []string{"awa run audit", "awa run audit -n 50 --json"},
		topic:    "maintenance",
	}},
	{name: "explain", run: runRunExplain, summary: "explain how the run cache would behave", caps: []capability{capRoot, capConfig, capJSON, capTrustMode}, operands: operandWrappedCommand, help: commandHelp{
		usage: []string{"run explain -- <command> [args...]", "run explain --last", "run explain --from-run <id> --to-now"},
		long:  "Compute the same key and cacheability decision awa run would, without executing or recording. Reports the outcome (hit/miss/uncached/disabled), the reason, and the nearest candidates. It is a diagnostic and always exits 0. In command mode (-- <command>) it accepts the same input/policy flags as run; the stored-run modes (--last/--from-run) take no other flags.",
		flags: []flagHelp{
			{"--last", "explain the most recent recorded run", ""},
			{"--from-run <id>", "explain a stored run's inputs against now (needs --to-now)", ""},
			{"--to-now", "compare the selected run's inputs to the current state", ""},
			{"--scope <path>", "replace the run input scope (command mode)", ""},
			{"--include <path>", "add an input path to the scope (command mode)", ""},
			{"--exclude <pattern>", "exclude inputs matching a pattern (command mode)", ""},
			{"--cwd <path>", "resolve the key as if run in this directory (command mode)", ""},
			{"--refresh", "model run's --refresh policy (command mode)", ""},
			{"--no-cache", "model run's --no-cache policy (command mode)", ""},
			{"--no-cache-failures", "model run's --no-cache-failures policy (command mode)", ""},
			{"--allow-skipped-inputs", "model run's --allow-skipped-inputs policy (command mode)", ""},
			{"--allow-tty", "model run's --allow-tty stdin (command mode)", ""},
			{"--stdin <mode>", "model run's --stdin selection: null (command mode)", ""},
		},
		examples: []string{"awa run explain --stdin null -- go test ./...", "awa run explain --last"},
		topic:    "run",
	}},
}

// runRun handles "awa run". It either dispatches a reserved subcommand (ls, log,
// show, rm, explain, audit) or runs a wrapped command through the cache. The command is the
// operands after "--", or — in the short form — the first non-flag token of the
// arguments and everything after it.
func runRun(w *output.Writer, inv invocation) error {
	// --help is owned by run (route delegates here) because run has subcommands and a
	// wrapped-child boundary. Handle it before any project or lock work.
	if inv.options.Help {
		return runWrapperHelp(w, inv)
	}
	// A reserved subcommand is named by the first argument, before any "--". This
	// holds even when operands follow (e.g. "run explain -- <cmd>"), since explain
	// takes a command after "--". Running an executable that shares a subcommand's
	// name still works through "run -- <name>", where the name lands in operands and
	// inv.args is empty.
	if len(inv.args) > 0 {
		if sc := lookupSubcommand(runSubcommands, inv.args[0]); sc != nil {
			return dispatchSubcommand(w, "run", sc, inv)
		}
	}

	flags, stop, err := parseRunFlags(inv.args)
	if err != nil {
		return err
	}

	var argv []string
	if len(inv.operands) > 0 {
		// The command is literal after "--"; everything before it must be a
		// run-local flag, never a stray token.
		if stop != len(inv.args) {
			return usageErrorf("unexpected argument %q before --; run-local flags must precede --", inv.args[stop])
		}
		argv = inv.operands
	} else {
		// Short form: the child command begins at inv.args[stop]. An awa-global flag
		// consumed after that boundary is ambiguous — it could be meant for awa or for
		// the child — so fail loudly and point at "--" rather than silently steal it.
		if stop < len(inv.args) {
			if err := ambiguousTailGlobal(inv.tail, stop); err != nil {
				return err
			}
		}
		argv = inv.args[stop:]
	}
	if len(argv) == 0 {
		return usageErrorf("run requires a command\nusage: awa run -- <command> [args...]")
	}

	return executeRun(w, inv, flags, argv)
}

// runWrapperHelp renders "--help" for the run wrapper. A reserved subcommand token
// shows that subcommand's help; a wrapped short-form command with --help after the
// child boundary is the same ambiguity as any other stolen global (fix with --);
// otherwise it shows run's own help. It does no project or lock work.
func runWrapperHelp(w *output.Writer, inv invocation) error {
	if len(inv.args) > 0 {
		if sc := lookupSubcommand(runSubcommands, inv.args[0]); sc != nil {
			// "explain" also wraps a child command in its short form, so a --help stolen
			// from after that child ("run explain mytool --help") is ambiguous exactly
			// like "run mytool --help" — apply the same boundary check before showing
			// explain's own help. The non-wrapping subcommands (ls/log/show/rm) take no
			// child, so a trailing --help is unambiguously theirs. Flag-parse errors stay
			// lenient here: --help wins, and the execute path surfaces them otherwise.
			if sc.name == "explain" {
				rest := inv.args[1:]
				if _, stop, err := parseExplainFlags(rest); err == nil {
					if aerr := explainChildAmbiguity(inv, rest, stop); aerr != nil {
						return aerr
					}
				}
			}
			writeHelpBody(w, "awa run "+sc.name, subcommandHelp("run", *sc), hasCap(sc.caps, capJSON))
			return nil
		}
		// A non-reserved first token is a wrapped short-form command. --help was
		// consumed as an awa global; if it landed after the child boundary it is
		// ambiguous, exactly like "awa run mytool --json".
		_, stop, err := parseRunFlags(inv.args)
		if err != nil {
			return err
		}
		if stop < len(inv.args) {
			if err := ambiguousTailGlobal(inv.tail, stop); err != nil {
				return err
			}
		}
	}
	writeHelpBody(w, "awa run", runCmdHelp, true)
	return nil
}

// ambiguousTailGlobal reports a usage error when an awa-global flag appears at or after the
// wrapped child's first token in a short-form run. It reads the parser's typed tail
// classification rather than re-parsing argv: it counts the command-arg tokens (which map
// one-to-one to inv.args) so its running count lines up with childArgsPos — the index in
// inv.args of the child's first token — and flags any global whose position lands past it.
// Such a global sits inside the child's region, where awa cannot tell whether it was meant
// for awa or the command; the fix is always to move awa flags before the command or use
// "--", so the message names both.
func ambiguousTailGlobal(tail []tailToken, childArgsPos int) error {
	args := 0
	for _, tok := range tail {
		if tok.class == tailGlobal {
			if args > childArgsPos {
				return usageErrorf(
					"ambiguous flag %q after the command: awa cannot tell whether it is meant for awa or for the command\n"+
						"put awa flags before the command, or use -- to pass everything after it to the command:\n"+
						"  awa run -- <command> [args...]", tok.name)
			}
			continue
		}
		args++
	}
	return nil
}

// runFlags are the parsed run-local options.
type runFlags struct {
	scope           []string
	scopeSet        bool
	include         []string
	exclude         []string
	cwd             string
	cwdSet          bool
	refresh         bool
	noCache         bool
	noCacheFailures bool
	allowSkipped    bool
	allowTTY        bool
	// stdinNull records that --stdin null was given. It is presence evidence for
	// validation (the --allow-tty conflict, the stored-explain override check) and is
	// normalized once by effectiveStdin; it is never keyed or stored.
	stdinNull bool
	record    bool
	// recordSkipEffectDirs are the literal --record-skip-effect-dir operands, in order.
	// They are run-only and valid only with an explicit --record.
	recordSkipEffectDirs []string
	// display is the per-invocation terminal display mode (--display). It defaults
	// to full and never affects capture, the cache key, or the exit code.
	display inspect.DisplayMode
}

// parseRunFlags consumes the leading run-local flags of args and returns them
// along with the index of the first token that is not a run-local flag — the
// start of the command in the short form, or len(args) when all tokens were
// flags. An unknown flag before the command begins is a usage error pointing at
// "--".
func parseRunFlags(args []string) (runFlags, int, error) {
	f := runFlags{display: inspect.DefaultDisplayMode()}
	i := 0
	for i < len(args) {
		tok := args[i]
		i++
		name, value, hasValue := splitFlag(tok)
		// --display and --record are run-only: they shape this invocation's terminal
		// output and history recording, which have no meaning for the dry-run
		// "run explain" (it never executes or records). They are handled here rather
		// than in the applyRunFlag set shared with explain, so explain rejects them
		// loudly instead of accepting them as a silent no-op.
		if name == "--display" {
			v, err := requireValue(name, value, hasValue, args, &i)
			if err != nil {
				return runFlags{}, 0, err
			}
			mode, err := inspect.ParseDisplayMode(v)
			if err != nil {
				return runFlags{}, 0, usageErrorf("%v", err)
			}
			f.display = mode
			continue
		}
		if name == "--record" {
			if err := noValue(name, hasValue); err != nil {
				return runFlags{}, 0, err
			}
			f.record = true
			continue
		}
		if name == "--record-skip-effect-dir" {
			v, err := requireValue(name, value, hasValue, args, &i)
			if err != nil {
				return runFlags{}, 0, err
			}
			f.recordSkipEffectDirs = append(f.recordSkipEffectDirs, v)
			continue
		}
		handled, err := applyRunFlag(&f, name, value, hasValue, args, &i)
		if err != nil {
			return runFlags{}, 0, err
		}
		if handled {
			continue
		}
		// Not a run-local flag. An unknown flag has no owner here — the command
		// must start with an executable, not a dash — so point the user at "--".
		if strings.HasPrefix(tok, "-") && tok != "-" {
			return runFlags{}, 0, usageErrorf("unknown flag %q for run; use -- to pass it to the command", tok)
		}
		// A bare token begins the command (short form). Back up to include it.
		return f, i - 1, nil
	}
	return f, i, nil
}

// applyRunFlag consumes one shared run-local flag into f, reading a separate value
// token (advancing i) for flags that take one. It returns handled=false when name is
// not one of these flags, so the caller can fall back to its own handling. This is
// the single definition of the input/policy flags shared by "run" and command-mode
// "run explain"; the execution-only flags (--display, --record) are handled by
// parseRunFlags directly so explain does not accept them.
func applyRunFlag(f *runFlags, name, value string, hasValue bool, args []string, i *int) (bool, error) {
	switch name {
	case "--scope":
		v, err := requireValue(name, value, hasValue, args, i)
		if err != nil {
			return false, err
		}
		f.scope = append(f.scope, v)
		f.scopeSet = true
	case "--include":
		v, err := requireValue(name, value, hasValue, args, i)
		if err != nil {
			return false, err
		}
		f.include = append(f.include, v)
	case "--exclude":
		v, err := requireValue(name, value, hasValue, args, i)
		if err != nil {
			return false, err
		}
		f.exclude = append(f.exclude, v)
	case "--cwd":
		v, err := requireValue(name, value, hasValue, args, i)
		if err != nil {
			return false, err
		}
		f.cwd = v
		f.cwdSet = true
	case "--refresh":
		if err := noValue(name, hasValue); err != nil {
			return false, err
		}
		f.refresh = true
	case "--no-cache":
		if err := noValue(name, hasValue); err != nil {
			return false, err
		}
		f.noCache = true
	case "--no-cache-failures":
		if err := noValue(name, hasValue); err != nil {
			return false, err
		}
		f.noCacheFailures = true
	case "--allow-skipped-inputs":
		if err := noValue(name, hasValue); err != nil {
			return false, err
		}
		f.allowSkipped = true
	case "--allow-tty":
		if err := noValue(name, hasValue); err != nil {
			return false, err
		}
		f.allowTTY = true
	case "--stdin":
		v, err := requireValue(name, value, hasValue, args, i)
		if err != nil {
			return false, err
		}
		// The CLI vocabulary is narrower than the persisted one: only null is a
		// selectable mode, so this deliberately does not defer to ParseStdinMode.
		if v != "null" {
			return false, usageErrorf("invalid --stdin value %q (only null is accepted)", v)
		}
		f.stdinNull = true
	default:
		return false, nil
	}
	return true, nil
}

// hasRunLocalOverrides reports whether any shared input/policy flag that only makes
// sense for a command-mode explain was set. The stored-run modes (--last/--from-run)
// reconstruct their facts from the entry and the current config, so these flags would
// be silently ignored; rejecting them keeps the contract honest. (--record/--display
// are run-only and explain never parses them, so they cannot reach here.)
func hasRunLocalOverrides(f runFlags) bool {
	return f.scopeSet || f.cwdSet || len(f.include) > 0 || len(f.exclude) > 0 ||
		f.refresh || f.noCache || f.noCacheFailures || f.allowSkipped || f.allowTTY || f.stdinNull
}

// validateStdinFlags rejects contradictory stdin selections shared by run and
// command-mode explain. It runs on parsed flags, so either flag order is caught, and
// before any project or configuration work.
func validateStdinFlags(f runFlags) error {
	if f.stdinNull && f.allowTTY {
		return usageErrorf("--stdin null and --allow-tty cannot be combined")
	}
	return nil
}

// effectiveStdin is the one stdin selection rule for run and command-mode explain.
// An explicit --stdin null selects the null device without looking at awa's own
// stdin; otherwise the caller's descriptor decides, as detectStdinMode describes.
func effectiveStdin(f runFlags) (runcache.StdinMode, bool) {
	if f.stdinNull {
		return runcache.StdinNull, false
	}
	return detectStdinMode(f.allowTTY), f.allowTTY
}

// executeRun resolves the project, builds the run request, runs it through the
// cache, and renders the outcome. It returns the wrapped command's exit code via
// commandExit so awa's process exit matches the command's.
func executeRun(w *output.Writer, inv invocation, flags runFlags, argv []string) error {
	if flags.noCache && flags.refresh {
		return usageErrorf("--no-cache and --refresh cannot be combined")
	}
	// --refresh means "ignore any hit but publish a fresh reusable result", which is
	// the opposite of --record's "never publish a reusable result". Combining them is
	// contradictory, so reject it rather than silently letting record-only win.
	if flags.record && flags.refresh {
		return usageErrorf("--record and --refresh cannot be combined")
	}
	// An effect omission is safe only because an explicit recording never reads or
	// publishes a reusable entry; no other non-reusable mode substitutes for it.
	if len(flags.recordSkipEffectDirs) > 0 && !flags.record {
		return usageErrorf("--record-skip-effect-dir requires --record: only an explicit recording may omit effect observation")
	}
	if err := validateStdinFlags(flags); err != nil {
		return err
	}

	proj, layout, resolved, err := loadProjectConfigFull(inv.options)
	if err != nil {
		return err
	}
	cfg := resolved.Config()
	// A run writes captured output and metadata into .awa/; keep the git guard intact
	// before growing that state. Restoration is silent when the guard is only missing.
	if err := guardPreflight(w, proj, true); err != nil {
		return err
	}

	cwd, err := os.Getwd()
	if err != nil {
		return genericErrorf("determining current directory: %v", err)
	}

	execCWD, absDir, err := resolveExecCWD(layout.Root(), cwd, flags)
	if err != nil {
		return err
	}

	overrides, err := resolveScopeOverrides(layout.Root(), cwd, flags)
	if err != nil {
		return err
	}
	skipEffectDirs, err := resolveRecordSkipEffectDirs(layout.Root(), cwd, flags.recordSkipEffectDirs)
	if err != nil {
		return err
	}

	stdinMode, ttyAllowed := effectiveStdin(flags)

	svc, indexClosed, err := buildRunService(inv.invCtx(), layout, cfg, indexMutable, warnPatterns(w), w.Diagnostic)
	if err != nil {
		return err
	}
	// Normally svc.Run's lock release has closed the index and the call below only
	// reports; this covers a return before that, where nothing is open or reported.
	defer func() { _ = indexClosed() }()

	// Display is a per-invocation presentation concern, decided here at the CLI
	// boundary; capture and caching are unaffected. On a miss the child streams are
	// teed to these sinks while the store captures the full payload, so choosing a
	// bounded sink (a line ring) or none (io.Discard) never changes what is stored or
	// keyed. Command output is discarded from stdout in JSON mode (it is reported via
	// metadata), so a JSON envelope is never polluted by command bytes. Using the
	// Writer's streams — not the process globals — honors the streams passed to cli.Run.
	mode := flags.display
	outW, errW := w.Stdout(), w.Stderr()
	var ringOut, ringErr *inspect.LineRing
	switch {
	case inv.options.JSON:
		outW, errW = io.Discard, io.Discard
	case mode.Kind() == inspect.DisplayFull:
		// Keep the real terminal streams — traditional behavior.
	case mode.Kind() == inspect.DisplayTail:
		ringOut = inspect.NewLineRing(mode.Tail().Lines())
		ringErr = inspect.NewLineRing(mode.Tail().Lines())
		outW, errW = ringOut, ringErr
	case mode.Kind() == inspect.DisplaySummary:
		// Retain a bounded window to build the summary excerpt from on a miss.
		ringOut = inspect.NewLineRing(summaryRetainLines)
		ringErr = inspect.NewLineRing(summaryRetainLines)
		outW, errW = ringOut, ringErr
	default: // none
		outW, errW = io.Discard, io.Discard
	}

	res, err := svc.Run(inv.invCtx(), apprun.Request{
		Project:    proj,
		Config:     cfg,
		Argv:       argv,
		CWD:        execCWD,
		AbsDir:     absDir,
		Scope:      overrides,
		StdinMode:  stdinMode,
		TTYAllowed: ttyAllowed,

		RecordEffectOmissions: skipEffectDirs,
		Policy: apprun.Policy{
			Refresh:            flags.refresh,
			NoCache:            flags.noCache,
			NoCacheFailures:    flags.noCacheFailures,
			AllowSkippedInputs: flags.allowSkipped,
			Record:             flags.record,
		},
		Stdout: outW,
		Stderr: errW,
	})
	// The index closes inside the lock release; a failed close is the run's own
	// failure, reported beside the child's outcome and any stored record.
	err = withIndexClose(err, indexClosed())
	failure := func(err, delivery error) error {
		_, primary := lockrelease.Split(err)
		return classifyWithDelivery(err, delivery, runCompleted(res, primary != nil), func(err error) error {
			var refusal *apprun.EnvRequirementError
			if errors.As(err, &refusal) {
				return envRequirementRefusal(refusal.Requirement, resolved.OriginOf("run.required_env"))
			}
			return classifyRunError(err)
		})
	}
	if err != nil || res.Delivery != nil {
		// A run that failed after it completed — recording it, delivering its live
		// output, or releasing its lock — still ran: the child's outcome and any
		// confirmed record are reported with the failure, and the exit is awa's, not the
		// child's. The output the requested display holds is shown first, from the same
		// owners as ever (a miss's live rings, a hit's replay); the footer is not, since
		// the invocation failed.
		var delivery error
		if res.Delivery != nil {
			delivery = outputFailure("displaying the command's output", res.Delivery, false)
		}
		if !inv.options.JSON {
			derr, serr := renderRunDisplay(w, svc, mode, res, ringOut, ringErr)
			if serr != nil {
				w.Diagnostic("note: could not display the replayed output: " + serr.Error())
			}
			if delivery == nil {
				delivery = derr
			}
		}
		return failure(err, delivery)
	}

	// The inline cache diagnosis is presentation, not correctness: a failure to build
	// it must never change what the run stored or its exit code, so a non-fatal error
	// degrades to "no diagnosis" with a note rather than failing the command.
	diag, derr := svc.DiagnoseRun(inv.invCtx(), res, cfg.Run.TTL)
	if derr != nil {
		diag = apprun.RunInlineDiagnosis{}
		if !inv.options.JSON {
			w.Diagnostic("note: could not diagnose cache miss: " + derr.Error())
		}
	}

	if inv.options.JSON {
		if err := w.JSON("run", runView(res, mode, diag)); err != nil {
			return genericErrorf("%v", err)
		}
		// An undelivered run document is an awa failure, never the child's exit; the
		// completed run is named on stderr instead of in a document that did not arrive.
		if werr := w.Err(); werr != nil {
			return failure(nil, outputFailure("writing the run document", werr, w.Wrote()))
		}
		return &commandExit{code: res.ExitCode}
	}

	delivery, serr := renderRunDisplay(w, svc, mode, res, ringOut, ringErr)
	switch {
	case serr != nil:
		// A stored output that could not be read keeps its own classification (a
		// corrupt store is 5); an undelivered display beside it is added, not
		// substituted. The replay did not complete, so it is not named as done.
		return classifyWithDelivery(serr, delivery, "", classifyRunError)
	case delivery != nil:
		return failure(nil, delivery)
	}
	emitRunFooter(w, res, diag)
	return &commandExit{code: res.ExitCode}
}

// emitRunFooter prints the compact review footer after a real execution or a cache
// hit, following the output RFC's compact-run-footer grammar. It leads with one
// summary row — storage or replay state, run identity, exit, duration and cwd, plus a
// technical non-reuse reason — then the exact stored-output inspection command. Any
// further line is conditional on a fact that could mislead if hidden: validation
// replay/policy limits, capture truncation, skipped inputs, observed mutation with its
// before/after compare, the effect and cache diagnoses, and latency notes. All footer
// lines go to stderr as diagnostics so a piped stdout receives only the command's bytes.
//
// The footer never prints an executable follow-up rebuilt from the command's argv:
// a joined, clipped or shell-guessed command line is not the invocation that ran. The
// stored run is addressed by its exact id instead.
//
// The footer is presentation: it never changes the process exit code. If the summary
// cannot be built — an impossible-state guard tripping, which means a domain bug —
// it reports that as a diagnostic and prints nothing further, so the user still gets
// the command's real exit code rather than an awa error swallowing it.
func emitRunFooter(w *output.Writer, res apprun.Result, diag apprun.RunInlineDiagnosis) {
	sum, err := apprun.NewRunExecutionSummary(res)
	if err != nil {
		w.Diagnostic("warning: could not summarize run (internal): " + err.Error())
		return
	}
	w.Diagnostic(runSummaryLine(sum, res.Reuse))

	// Facts, then risks, then the exact follow-ups, per the output RFC's section order.
	if v := res.Execution.KeyInput.Validation; v != nil {
		if res.Status == runcache.CacheHit {
			w.Diagnostic("replay: " + validationReplayLine(v))
		} else {
			w.Diagnostic("policy: " + validationPolicyLine(v))
		}
		if line := identityFactsLine(v, res.Execution.PostRunFacts, res.Status == runcache.CacheHit, res.Execution.ProbeAuthorization); line != "" {
			w.Diagnostic("facts: " + line)
		}
	}
	if o := res.Execution.RecordEffectOmissions; !o.Empty() {
		w.Diagnostic("omitted: " + recordOmissionLine(o.Dirs))
	}
	emitTruncationBanner(w, res.Execution.Output)
	for _, line := range observationLimitLines(res, summaryReason(sum, res.Reuse), res.EffectDiagnosis != nil) {
		w.Diagnostic(line)
	}
	if summaryReason(sum, res.Reuse) == runcache.ReasonStdinNotKeyed {
		if why := stdinNotKeyedReason(res.Execution.KeyInput.StdinMode); why != "" {
			w.Diagnostic("note: stdin " + why)
		}
	}
	// Observed mutation is always a visible risk; the exact before/after compare joins
	// it only when both observations were recorded. A clean run — reusable or
	// deliberately non-reusable history — gets no compare, which would be empty noise.
	if sum.Mutated {
		w.Diagnostic("warning: observed state changed during this run's execution window; its result is not replayable")
	}
	compare := sum.Mutated && sum.PrePostCompareAvailable()
	emitEffectDiagnosis(w, res.EffectDiagnosis)

	if sum.Recorded && !sum.RunID.IsZero() {
		w.Diagnostic(fmt.Sprintf("inspect: awa run show %s --tail 200", sum.RunID.String()))
	} else {
		w.Diagnostic("note: output not stored (run not recorded); nothing to inspect later")
	}
	if compare {
		w.Diagnostic("compare: awa changes " + prePostCompareRef(sum.RunID.String()))
	}
	emitCacheDiagnosis(w, res, sum, diag)

	// Latency diagnostics come last: a slow-but-known cause (a huge watched effect root
	// that dominated state observation) with a safe next step, bounded to one or two
	// notes and already selected by the app layer. They stay quiet when nothing crossed
	// the interactive threshold.
	emitPerformanceNotes(w, res.Performance)
}

// runSummaryLine renders the footer's one summary row in the compact key=value scan
// grammar: `awa run: <state> [<short-id>] exit=<exit> duration=<N.Ns> cwd=<cwd>`, with
// a trailing `not-reusable(<reason>)` only for a technical or evidence reason. A hit is
// labeled as a replay so it never reads as a fresh execution. Deliberate recording
// (--record or --no-cache) is already named by the record-only state, so repeating its
// reason would present chosen history as a cache defect. The cwd is escaped like a
// command preview so a control character cannot become terminal formatting.
func runSummaryLine(sum apprun.RunExecutionSummary, reuse runcache.ReuseState) string {
	var b strings.Builder
	b.WriteString("awa run: ")
	if sum.State == apprun.RunStateHit {
		b.WriteString("hit (replay)")
	} else {
		b.WriteString(sum.State.String())
	}
	if !sum.RunID.IsZero() {
		b.WriteString(" " + sum.RunID.Short())
	}
	fmt.Fprintf(&b, " exit=%s duration=%s cwd=%s", exitLabel(sum.Exit), durationLabel(sum.Duration), commandText([]string{footerCWD(sum.CWD)}))
	if r := summaryReason(sum, reuse); r != "" {
		fmt.Fprintf(&b, " not-reusable(%s)", r)
	}
	return b.String()
}

// summaryReason is the non-reuse reason the summary row names: the canonical reason of
// a non-reusable result, or none for a reusable one or for deliberate recording, which
// its record-only state already names.
func summaryReason(sum apprun.RunExecutionSummary, reuse runcache.ReuseState) runcache.MismatchReason {
	if sum.Reusable || (sum.Recorded && deliberateRecording(reuse)) {
		return ""
	}
	return sum.Reason
}

// observationLimitLines renders the execution's incomplete observations from its own
// typed facts, independently of the primary reuse reason: a deliberate recording, or
// a run blocked by another reason, can still have skipped inputs, a failed post-run
// observation or unobservable watched output, and hiding them behind that reason would
// present partial evidence as complete. A limit the summary row already names as its
// reason (shown), or the effect diagnosis already explains (effectExplained), is not
// repeated. An unknown observation is reported as unknown, never as a change.
func observationLimitLines(res apprun.Result, shown runcache.MismatchReason, effectExplained bool) []string {
	var lines []string
	exec := res.Execution
	if s := exec.Skipped; s.Count > 0 {
		switch {
		case s.Allowed:
			// The flag permits only the skip; whether the run is reusable stays the
			// summary's verdict, so the line claims nothing about reuse.
			lines = append(lines, fmt.Sprintf("warning: %d input(s) skipped (not read); skipping permitted by --allow-skipped-inputs", s.Count))
		case shown != runcache.ReasonSkippedInputs:
			lines = append(lines, fmt.Sprintf("warning: %d input(s) skipped (not read); this run's observation is incomplete", s.Count))
		default:
			// The summary row already names skipped-inputs as the reason; only the
			// count it cannot carry is added.
			lines = append(lines, fmt.Sprintf("warning: %d input(s) skipped (not read)", s.Count))
		}
		if sample := skippedSampleText(s); sample != "" {
			lines = append(lines, "skipped: "+sample)
		}
	}
	if exec.Mutation.ScanFailed() && shown != exec.Mutation.Reason() {
		lines = append(lines, "warning: the post-run observation failed; whether observed state changed during this run is unknown")
	}
	if exec.EffectGuard.Unavailable() && !effectExplained && shown != exec.EffectGuard.Reason() {
		lines = append(lines, "warning: watched generated-output state could not be observed safely; its state after this run is unknown")
	}
	return lines
}

// maxHumanSkippedSamples bounds the skipped-input samples a human view prints. The
// stored and JSON samples are already bounded; this is presentation only.
const maxHumanSkippedSamples = 3

// skippedSampleText renders the already-bounded skipped-input samples as
// `path (reason), ...`, with the paths escaped and the uncovered remainder of the count
// stated. It is empty when the observation carries no sample; it never infers one.
func skippedSampleText(s runcache.SkippedSummary) string {
	if len(s.Samples) == 0 {
		return ""
	}
	n := min(len(s.Samples), maxHumanSkippedSamples)
	parts := make([]string, 0, n)
	for _, sm := range s.Samples[:n] {
		parts = append(parts, humanFieldText(sm.Path)+" ("+humanFieldText(sm.Reason)+")")
	}
	text := strings.Join(parts, ", ")
	if more := s.Count - n; more > 0 {
		text += fmt.Sprintf(" (+%d more)", more)
	}
	return text
}

// stdinNotKeyedReason explains, from a stdin mode, why that stdin kept the invocation
// out of the key, as a predicate of "stdin" each surface labels in its own layout. An
// inherited character device is not proof of a terminal: /dev/null is one too. Null
// stdin is keyed, so it has no reason.
func stdinNotKeyedReason(mode runcache.StdinMode) string {
	switch mode {
	case runcache.StdinPipe:
		return "was piped or redirected, so its bytes are not part of the key; use --stdin null only if the command reads no input"
	case runcache.StdinTTY:
		return "was an inherited character device under --allow-tty (a terminal, or a device such as /dev/null), so its input is not part of the key"
	default:
		return ""
	}
}

// emitTruncationBanner writes a per-stream notice whenever a run's stored output is
// incomplete because the command exceeded the capture limit. This is capture-limit
// truncation — the stored evidence itself is partial — and is deliberately distinct
// from display overflow ("earlier lines omitted"), which only means the current view
// is a window onto a complete payload. The banner names the stream and the exact
// omitted byte count so a full replay, a tail, or a grep of the stored payload can
// never be mistaken for the complete command output. All lines go to stderr so a
// piped stdout still receives only the command's bytes. It is a no-op when capture
// was disabled (out == nil) or nothing was truncated.
func emitTruncationBanner(w *output.Writer, out *apprun.Output) {
	if out == nil {
		return
	}
	if out.Stdout.Truncated {
		w.Diagnostic(truncationNotice("stdout", out.Stdout.OmittedBytes))
	}
	if out.Stderr.Truncated {
		w.Diagnostic(truncationNotice("stderr", out.Stderr.OmittedBytes))
	}
}

// truncationNotice is the single wording for a capture-limit truncation warning,
// shared by every surface that reports partial stored output (the run footer and
// run show) so the phrasing and omitted-byte count can never drift between them.
func truncationNotice(stream string, omitted int64) string {
	return fmt.Sprintf("truncated: stored %s is incomplete evidence — %d bytes omitted at the capture limit", stream, omitted)
}

// prePostCompareRef renders the `awa changes` range that diffs a run's recorded
// before/after observations from an already-chosen id token, so the ref grammar has a
// single source of truth. Both the footer and the machine-readable JSON suggestion pass
// the full id, so the command is an unambiguous invocation rather than a display-only
// prefix.
func prePostCompareRef(idToken string) string {
	return fmt.Sprintf("run:%s:before..run:%s:after", idToken, idToken)
}

// emitCacheDiagnosis appends the bounded inline cache diagnosis to the footer: for a
// clean miss (one that became reusable or was left uncached) with a nearest previous
// run, it names that run, why it is not reusable, its recorded effect omission if any, a
// bounded changed-input sample, at most one advisory hint, and one follow-up: `run ls --near`, or, for a deliberately
// recorded nearest run, the `run show` command that reads its output.
//
// It stays quiet where it would only repeat what the footer already said: a hit needs
// no diagnosis, and a mutating or record-only run already leads with its own reason
// (and, for a mutating run, the pre/post compare command). There is no unconditional
// `run explain` pointer: rebuilding the command line from argv would offer a joined,
// possibly clipped command as if it were the invocation that ran. The typed JSON
// suggestions still carry the explain action with its exact argv.
func emitCacheDiagnosis(w *output.Writer, res apprun.Result, sum apprun.RunExecutionSummary, diag apprun.RunInlineDiagnosis) {
	if res.Status == runcache.CacheHit {
		return
	}
	if diag.Nearest == nil || (sum.State != apprun.RunStateStored && sum.State != apprun.RunStateUncached) {
		return
	}

	n := diag.Nearest
	w.Diagnostic("cache diagnosis:")
	reason := "not-reusable"
	if n.Reason != "" {
		reason = fmt.Sprintf("not-reusable(%s)", n.Reason)
	}
	w.Diagnostic(fmt.Sprintf("  nearest previous: %s %s", n.Entry.ID.Short(), reason))
	// One compact detail from the shared renderer, so this preview names the same
	// watched-state fact status and the deeper surfaces do — and stays silent on the
	// same rootless candidates they do, rather than paraphrasing the reason above.
	if detail := effectDetail(n.Effect); detail != "" {
		w.Diagnostic("  effect: " + detail)
	}
	if o := n.Entry.RecordEffectOmissions; !o.Empty() {
		w.Diagnostic("  recorded omission: " + recordOmissionLine(o.Dirs))
	}
	if n.Changed != nil && len(n.Changed.Paths()) > 0 {
		w.Diagnostic("  changed inputs: " + changedInputsLabel(n.Changed))
	}
	// Advisory only: a hint suggests where a [run] exclude might belong; it never
	// implies the path is safe to ignore and never removes it from the sample above.
	if len(n.Hints) > 0 {
		w.Diagnostic("  hint: review [run] excludes near " + humanFieldText(n.Hints[0].Suggestion))
	}
	// A deliberately recorded nearest run is history to read, not a near miss to
	// chase; every other reason keeps the near-miss pointer.
	if history, ok := recordedHistoryFollowUp(*n); ok {
		w.Diagnostic("  history: " + history)
	} else {
		w.Diagnostic("  near: awa run ls --near")
	}
}

// changedInputsLabel renders a bounded changed-path sample as a compact comma list
// with a "(+N more)" suffix when the sample is a truncated prefix of a larger set, so
// the footer names the drift without ever printing an unbounded path list.
func changedInputsLabel(s *runcache.ChangedPathSample) string {
	paths := s.Paths()
	names := make([]string, 0, len(paths))
	for _, p := range paths {
		names = append(names, humanFieldText(p.Path))
	}
	label := strings.Join(names, ", ")
	if s.Truncated() {
		label += fmt.Sprintf(" (+%d more)", s.Omitted())
	}
	return label
}

// footerCWD renders the run's execution cwd for the footer, showing the project root
// as "." rather than the empty string so the line always names a directory.
func footerCWD(cwd string) string {
	if cwd == "" {
		return "."
	}
	return cwd
}

// durationLabel renders a run duration to one decimal second, shared by the run
// footer and the summary view so they never drift.
func durationLabel(d time.Duration) string {
	return fmt.Sprintf("%.1fs", d.Seconds())
}

// reuseToken returns the recorded run's reuse classification as a stable machine
// token for JSON, or the empty string when nothing was recorded (so the field is
// omitted rather than reporting a misleading default).
func reuseToken(res apprun.Result) string {
	if !res.Recorded {
		return ""
	}
	return res.Reuse.String()
}

// replayRun streams a hit entry's stored output to the user. Both payloads are
// opened — and thereby verified against their recorded hashes — before either is
// copied, so a corrupt or missing stderr fails the hit loudly instead of leaving
// the user with a half-replayed result.
//
// Each stream's bytes are replayed exactly, but the whole stdout is written before
// the whole stderr. A miss streams the two concurrently, so cross-stream
// interleaving is not preserved on a hit; preserving it would need a multiplexed,
// timestamped capture.
//
// The destinations are Deliveries, so a failed write is kept on them rather than
// confused with a store read failure; stderr is still replayed after stdout could
// not be delivered, since it is output the user asked for and can still receive.
func replayRun(svc *apprun.Service, id runcache.RunID, stdout, stderr *output.Delivery) error {
	so, err := svc.OpenStdout(id)
	if err != nil {
		return err
	}
	defer func() { _ = so.Close() }()
	se, err := svc.OpenStderr(id)
	if err != nil {
		return err
	}
	defer func() { _ = se.Close() }()
	if _, err := io.Copy(stdout, so); err != nil && stdout.Err() == nil {
		return err
	}
	if _, err := io.Copy(stderr, se); err != nil && stderr.Err() == nil {
		return err
	}
	return nil
}

// Display rendering bounds. summaryRetainLines is the window kept while a miss
// streams, from which the summary excerpt is drawn; summaryExcerptMax caps how
// many lines a summary actually prints per stream.
const (
	summaryRetainLines = 200
	summaryExcerptMax  = 10
)

// builtinInterestingPattern selects the lines a summary highlights. It is a
// heuristic for human convenience only — a match (or the absence of one) is never
// proof of success or failure, which is why the wrapped command's exit code
// remains the authority.
var builtinInterestingPattern = regexp.MustCompile(`(?i)(passed|failed|\berror\b|\bwarning\b|panic|fatal|build succeeded)`)

// renderRunDisplay renders the requested display of a run that was selected from
// the cache or whose command started — completed or not — whether the invocation
// then succeeds or fails. The display owners are the ordinary ones: a hit replays
// through the stored-output path, and a miss draws on its live rings (full output
// already streamed, none stays silent), never on a record that may not exist.
// Nothing is shown for a command that never started.
//
// The child's bytes it writes — replayed streams, tail lines, summary excerpts —
// are output the user asked for, so a failed or short write is returned as the
// delivery failure; the labels around them are diagnostics and stay best-effort.
// source is a failure to read a hit's stored output, kept apart so the caller can
// classify it as the storage failure it is. Either may be set, or both.
func renderRunDisplay(w *output.Writer, svc *apprun.Service, mode inspect.DisplayMode, res apprun.Result, ringOut, ringErr *inspect.LineRing) (delivery, source error) {
	out, errOut := output.NewDelivery(w.Stdout()), output.NewDelivery(w.Stderr())
	switch {
	case res.Status == runcache.CacheHit && !res.RunID.IsZero():
		source = renderHitDisplay(w, out, errOut, svc, mode, res)
	case !res.Execution.StartedAt.IsZero():
		renderMissDisplay(w, out, errOut, mode, ringOut, ringErr)
	}
	for _, d := range []*output.Delivery{out, errOut} {
		if d.Err() != nil {
			return outputFailure("displaying the command's output", d.Err(), false), source
		}
	}
	return nil, source
}

// renderHitDisplay renders a cache hit's stored output according to the display
// mode. Full replays both payloads verbatim; none prints nothing; tail and
// summary read bounded views from the store so a large log is never loaded whole.
func renderHitDisplay(w *output.Writer, out, errOut *output.Delivery, svc *apprun.Service, mode inspect.DisplayMode, res apprun.Result) error {
	switch mode.Kind() {
	case inspect.DisplayFull:
		if err := replayRun(svc, res.RunID, out, errOut); err != nil {
			return err
		}
	case inspect.DisplayNone:
		// Suppress child output; diagnostics and footer still print.
	case inspect.DisplayTail:
		outLines, outOv, err := tailStored(svc.OpenStdout, res.RunID, mode.Tail())
		if err != nil {
			return err
		}
		errLines, errOv, err := tailStored(svc.OpenStderr, res.RunID, mode.Tail())
		if err != nil {
			return err
		}
		emitTail(w, "stdout", out, outLines, outOv)
		emitTail(w, "stderr", errOut, errLines, errOv)
	case inspect.DisplaySummary:
		limit, err := inspect.NewTailLimit(summaryRetainLines)
		if err != nil {
			return err
		}
		outPool, _, err := tailStored(svc.OpenStdout, res.RunID, limit)
		if err != nil {
			return err
		}
		errPool, _, err := tailStored(svc.OpenStderr, res.RunID, limit)
		if err != nil {
			return err
		}
		renderSummary(w, errOut, outPool, errPool)
	}
	return nil
}

// runLocks lets a test wrap the run presence lock; production uses it unchanged.
var runLocks = func(l apprun.LockAcquirer) apprun.LockAcquirer { return l }

// runStores lets a test wrap the run store; production uses it unchanged.
var runStores = func(s runcache.Store) runcache.Store { return s }

// runRunners lets a test wrap the process runner; production uses it unchanged.
var runRunners = func(r runcache.Runner) runcache.Runner { return r }

// renderMissDisplay renders a freshly executed run's output. Full output already
// streamed live, so full/none print nothing more here; tail and summary draw from
// the in-memory rings the live stream filled.
func renderMissDisplay(w *output.Writer, out, errOut *output.Delivery, mode inspect.DisplayMode, ringOut, ringErr *inspect.LineRing) {
	switch mode.Kind() {
	case inspect.DisplayFull, inspect.DisplayNone:
		// Full already streamed; none stayed silent.
	case inspect.DisplayTail:
		emitTail(w, "stdout", out, ringOut.Lines(), ringOut.Overflowed())
		emitTail(w, "stderr", errOut, ringErr.Lines(), ringErr.Overflowed())
	case inspect.DisplaySummary:
		renderSummary(w, errOut, ringOut.Lines(), ringErr.Lines())
	}
}

// tailStored reads the last limit lines of one stored stream, opening and closing
// the verified reader. It never loads the whole payload into memory.
func tailStored(open streamOpener, id runcache.RunID, limit inspect.TailLimit) ([]string, bool, error) {
	rc, err := open(id)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = rc.Close() }()
	return inspect.TailLines(rc, limit)
}

// emitTail prints a labeled tail: the header (and overflow note) goes to stderr as
// a diagnostic so a piped stdout receives only the tail bytes themselves. The lines
// go to dst, which keeps a failed write; once it has failed the rest are refused.
func emitTail(w *output.Writer, label string, dst *output.Delivery, lines []string, overflow bool) {
	if len(lines) == 0 {
		w.Diagnostic(fmt.Sprintf("%s: (no output)", label))
		return
	}
	note := ""
	if overflow {
		note = " — earlier lines omitted"
	}
	w.Diagnostic(fmt.Sprintf("last %d line(s) of %s%s:", len(lines), label, note))
	for _, l := range lines {
		if _, err := io.WriteString(dst, l+"\n"); err != nil {
			return
		}
	}
}

// renderSummary prints the bounded, non-authoritative summary display to stderr: a
// header plus a short excerpt of each stream. It is the display view for
// --display summary; the run's identity, exit, duration, inspect command, and any
// capture-limit truncation are carried once by the footer (emitRunFooter), so this
// view does not repeat them. It is a terminal convenience: machine consumers should
// use --json or "run show". The excerpt lines are the child's output and go to
// excerpts, which keeps a failed write; the labels are diagnostics.
func renderSummary(w *output.Writer, excerpts *output.Delivery, outPool, errPool []string) {
	// A display header, distinct from the footer's "awa run:" state line: it explains
	// why the terminal output is bounded. Each excerpt below carries its own "not a
	// complete log" caveat, so this line does not repeat it. Capture-limit truncation
	// is reported authoritatively (per stream, with byte counts) by the footer's
	// truncation banner, so it is not repeated here either.
	w.Diagnostic("summary view: full output hidden; excerpt below")
	emitExcerpt(w, excerpts, "stdout", outPool)
	emitExcerpt(w, excerpts, "stderr", errPool)
}

// emitExcerpt prints a small bounded excerpt of one stream for the summary view,
// preferring lines that match the built-in interesting patterns and otherwise
// falling back to the last lines. It is always labeled as an excerpt.
func emitExcerpt(w *output.Writer, excerpts *output.Delivery, label string, pool []string) {
	if len(pool) == 0 {
		return
	}
	var hits []string
	for _, l := range pool {
		if builtinInterestingPattern.MatchString(l) {
			hits = append(hits, l)
		}
	}
	excerpt, kind := hits, "matched"
	if len(excerpt) == 0 {
		excerpt, kind = pool, "last"
	}
	if len(excerpt) > summaryExcerptMax {
		excerpt = excerpt[len(excerpt)-summaryExcerptMax:]
	}
	w.Diagnostic(fmt.Sprintf("  %s (%s lines, excerpt — not a complete log):", label, kind))
	for _, l := range excerpt {
		if _, err := io.WriteString(excerpts, "    "+l+"\n"); err != nil {
			return
		}
	}
}

// resolveExecCWD resolves the command's execution directory: --cwd relative to
// the caller's cwd, or the caller's cwd itself. It must stay within the project
// root, and is returned both as a root-relative ExecutionCWD (for the key) and as
// an absolute directory (for the process).
func resolveExecCWD(rootAbs, cwd string, flags runFlags) (runcache.ExecutionCWD, string, error) {
	target := cwd
	if flags.cwdSet {
		target = flags.cwd
		if !filepath.IsAbs(target) {
			target = filepath.Join(cwd, target)
		}
	}
	rel, err := projectRelPath(rootAbs, cwd, target)
	if err != nil {
		if flags.cwdSet {
			return runcache.ExecutionCWD{}, "", usageErrorf("--cwd %q is outside the project root", flags.cwd)
		}
		return runcache.ExecutionCWD{}, "", usageErrorf("current directory %s is outside the project root %s\nuse --cwd to choose a directory inside it", cwd, rootAbs)
	}
	execCWD, err := runcache.NewExecutionCWD(rel)
	if err != nil {
		return runcache.ExecutionCWD{}, "", usageErrorf("%v", err)
	}
	absDir := filepath.Join(rootAbs, filepath.FromSlash(rel))
	// The boundary check above is lexical, but the process runs in absDir with the OS
	// following any symlink component. A cwd reached through a link that points
	// outside the project would run the command outside the scanned tree — reading
	// unscanned data and caching a result that goes stale silently. Resolve both
	// sides and require the real cwd to stay within the real root.
	inside, err := dirWithinRoot(rootAbs, absDir)
	if err != nil {
		if flags.cwdSet {
			return runcache.ExecutionCWD{}, "", usageErrorf("--cwd %q is not a usable directory inside the project root: %v", flags.cwd, err)
		}
		return runcache.ExecutionCWD{}, "", usageErrorf("current directory %s cannot be resolved: %v", cwd, err)
	}
	if !inside {
		if flags.cwdSet {
			return runcache.ExecutionCWD{}, "", usageErrorf("--cwd %q resolves through a symlink to outside the project root", flags.cwd)
		}
		return runcache.ExecutionCWD{}, "", usageErrorf("current directory %s resolves through a symlink to outside the project root %s", cwd, rootAbs)
	}
	return execCWD, absDir, nil
}

// dirWithinRoot reports whether dir, with every symlink component resolved, stays
// within root once root's own symlinks are resolved too. Comparing real path to
// real path (rather than real to lexical) keeps a legitimately symlinked root —
// e.g. macOS /tmp -> /private/tmp — from reading as an escape. Both paths must
// exist; a missing directory is returned as an error.
func dirWithinRoot(rootAbs, dir string) (bool, error) {
	realRoot, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		return false, err
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false, err
	}
	rel, err := filepath.Rel(realRoot, realDir)
	if err != nil {
		return false, err
	}
	rel = filepath.ToSlash(rel)
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return false, nil
	}
	return true, nil
}

// resolveScopeOverrides resolves the --scope/--include/--exclude paths to clean
// project-root-relative form, rejecting any that escape the root.
func resolveScopeOverrides(rootAbs, cwd string, flags runFlags) (apprun.ScopeOverrides, error) {
	var ov apprun.ScopeOverrides
	if flags.scopeSet {
		ov.ScopeReplace = make([]string, 0, len(flags.scope))
		for _, p := range flags.scope {
			rel, err := projectRelPath(rootAbs, cwd, p)
			if err != nil {
				return apprun.ScopeOverrides{}, usageErrorf("--scope %q is outside the project root", p)
			}
			ov.ScopeReplace = append(ov.ScopeReplace, rel)
		}
	}
	for _, p := range flags.include {
		rel, err := projectRelPath(rootAbs, cwd, p)
		if err != nil {
			return apprun.ScopeOverrides{}, usageErrorf("--include %q is outside the project root", p)
		}
		ov.Include = append(ov.Include, rel)
	}
	for i, p := range flags.exclude {
		if problem := pattern.CarrierProblem(p, false); problem != "" {
			return apprun.ScopeOverrides{}, usageErrorf("--exclude[%d] %q %s", i, p, problem)
		}
		rel, err := projectRelPath(rootAbs, cwd, p)
		if err != nil {
			return apprun.ScopeOverrides{}, usageErrorf("--exclude %q is outside the project root", p)
		}
		ov.Exclude = append(ov.Exclude, rel)
	}
	return ov, nil
}

// resolveRecordSkipEffectDirs converts each literal --record-skip-effect-dir operand
// from the invocation cwd (never the child's --cwd) to a normalized project-relative
// directory, refusing an escape, the project root, and any path the named-validation
// directory rules reject (protected .git/.awa components included). Equivalent
// operands collapse to one. Nothing is resolved on disk: selection is by virtual path,
// so a not-yet-created directory can be named and no symlink is expanded.
func resolveRecordSkipEffectDirs(rootAbs, cwd string, operands []string) ([]string, error) {
	var out []string
	for _, op := range operands {
		rel, err := projectRelPath(rootAbs, cwd, op)
		if err != nil {
			return nil, usageErrorf("--record-skip-effect-dir %q is outside the project root", op)
		}
		if rel == "." {
			return nil, usageErrorf("--record-skip-effect-dir %q selects the project root: name a directory below it", op)
		}
		if problem := domainconfig.ValidationDirProblem(rel); problem != "" {
			return nil, usageErrorf("--record-skip-effect-dir %q: %s", op, problem)
		}
		if !slices.Contains(out, rel) {
			out = append(out, rel)
		}
	}
	return out, nil
}

// projectRelPath resolves arg (relative to cwd, or absolute) to a clean
// slash-separated path relative to the project root. Unlike parsePathFilters it
// keeps "." (the root), which is a valid run scope. A path that escapes the root
// is an error.
func projectRelPath(rootAbs, cwd, arg string) (string, error) {
	abs := arg
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(cwd, arg)
	}
	abs = filepath.Clean(abs)
	rel, err := filepath.Rel(filepath.Clean(rootAbs), abs)
	if err != nil {
		return "", err
	}
	rel = filepath.ToSlash(rel)
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return "", fmt.Errorf("path %q escapes root", arg)
	}
	return rel, nil
}

// detectStdinMode decides how the child's stdin is wired. A character device
// (a terminal, or /dev/null) carries no replayable data: it is connected to the
// null device by default, or inherited under --allow-tty. Inherited stdin (TTY,
// pipe, file, socket) may carry data that is not part of the cache key, so it is
// forced uncached by the application layer.
func detectStdinMode(allowTTY bool) runcache.StdinMode {
	info, err := os.Stdin.Stat()
	if err != nil {
		return runcache.StdinNull
	}
	if info.Mode()&os.ModeCharDevice != 0 {
		if allowTTY {
			return runcache.StdinTTY
		}
		return runcache.StdinNull
	}
	return runcache.StdinPipe
}

// indexMode selects which worktree index the run service's scanner is wired with.
// Making it explicit (rather than a bare bool) keeps the two distinct postures —
// authoritative maintenance and no index at all — legible at every call site.
//
// There is deliberately no read-only acceleration mode here. Every scan the run
// service performs is a cache decision — publishing a result, serving one, or telling
// a user which stored runs would replay — and those all set scanner Options.ForceRehash,
// which declines to consult the index at all. Wiring one would open a database whose
// every lookup is skipped. The read-only index remains the right tool for the callers
// that do reuse hashes (changes, diff, restore, state comparison), which is why
// lazyReadOnlyIndex still exists; it is simply not a posture a run service can be in.
type indexMode int

const (
	// indexNone wires no index: the scanner always re-hashes. Used by the non-scanning
	// subcommands (log/show/rm), which never look a path up, and by every scanning
	// read-only caller (status run-reuse, run explain, run ls), whose scans force a
	// rehash and would never consult one.
	indexNone indexMode = iota
	// indexMutable wires the writer index, opened by the run's writer lock after it
	// acquires presence (recovering a corrupt index under collector exclusion) and
	// before any scan, probe or child. Used only by the run write path, which
	// persists the scan it just performed so the other commands' reads stay accurate.
	indexMutable
)

// buildRunService wires the run service's composition root: the scanner (with its
// worktree index for hash reuse), the run store, the process runner and
// executable resolver, and the clock and environment reader. It returns a cleanup
// that closes the index if still open and reports any failed index close; the run
// write path joins it to its result, and callers with indexNone, which never open
// one, may ignore it. notify receives the writer index's recovery notice; only
// indexMutable uses it.
func buildRunService(ctx context.Context, layout paths.Layout, cfg domainconfig.Config, mode indexMode, warn patternWarner, notify func(string)) (*apprun.Service, func() error, error) {
	hasher := blake3hash.New()
	timeout := cfg.Locks.Timeout.Duration()
	// Opening the mutable worktree index mutates it (creates the database, switches
	// journal mode, may rebuild the schema, clears incomplete-scan markers), so it must
	// happen under the run presence lock — never at wiring time, where it would race a
	// collector rebuilding the index. The write path (run) therefore gets a writer
	// index that its lock opens after acquiring presence, before the first scan, and
	// that scan writes back what it read. Every other caller gets no index: the
	// read-only ones force a rehash and would never look a path up, and the
	// non-scanning subcommands (log/show/rm) never scan at all.
	var scn *scanner.Service
	var locks apprun.LockAcquirer = newPresenceLocker(ctx, layout, lockfile.OpRun, timeout)
	cleanup := func() error { return nil }
	switch mode {
	case indexMutable:
		idx := &writerIndex{dir: layout.IndexesDir()}
		scn = scanner.New(worktreefs.NewReporting(warn), hasher, idx)
		locks = indexedPresenceLocker{
			presence:  newPresenceLocker(ctx, layout, lockfile.OpRun, timeout),
			collector: newCollectorLocker(ctx, layout, lockfile.OpRun, timeout),
			layout:    layout,
			index:     idx,
			notify:    notify,
		}
		cleanup = idx.closeFailure
	case indexNone:
		// No index: the scanner always re-hashes and never persists.
		scn = scanner.New(worktreefs.NewReporting(warn), hasher, nil)
	default:
		panic(fmt.Sprintf("buildRunService: unhandled index mode %d", mode))
	}
	proc := process.New()
	svc := apprun.New(apprun.Deps{
		Scanner:        scn,
		Store:          runStores(runstore.New(layout, hasher)),
		Runner:         runRunners(proc),
		Prober:         proc,
		Grants:         probegrants.New(hasher),
		Resolver:       proc,
		EffectObserver: effectobserve.New(effectfs.New(hasher), hasher),
		Env:            osEnv{},
		Clock:          realClock{},
		Hasher:         hasher,
		AwaVersion:     app.VersionString(),
		Locks:          runLocks(locks),
		RmLocks:        newPresenceLocker(ctx, layout, lockfile.OpRunRm, timeout),
	})
	return svc, cleanup, nil
}

// lazyReadOnlyIndex defers a strictly read-only index open until its first Lookup,
// for scanning callers that hold no presence lock and do reuse indexed hashes: the
// changes, diff, restore and state-comparison paths. A mode=ro open never mutates the
// store, so it is safe outside the lock. The run service is not among its callers —
// its scans force a rehash — so this is the accelerator for reading the worktree, not
// for deciding what may be replayed.
// It is acceleration only and fail-soft: an open failure (absent, locked, stale,
// too-new, corrupt, or WAL/read-unsupported) is swallowed into a permanent-miss
// mode where every Lookup re-hashes, so a degraded index never fails the command.
// It opens on the first Lookup using that Lookup's context, so the open inherits the
// user command's cancellation without the struct having to retain a context.
type lazyReadOnlyIndex struct {
	once sync.Once
	dir  string
	idx  *sqliteindex.Index
}

// open opens the read-only index at most once, using ctx for the open's bounded
// metadata reads. On failure it leaves l.idx nil (permanent-miss mode); the error is
// intentionally not retained because a lost acceleration has no user action.
func (l *lazyReadOnlyIndex) open(ctx context.Context) *sqliteindex.Index {
	l.once.Do(func() {
		idx, err := sqliteindex.OpenReadOnly(ctx, l.dir)
		if err != nil {
			return
		}
		l.idx = idx
	})
	return l.idx
}

// Lookup accelerates a path through the read-only index when one opened, and returns
// a plain miss otherwise so the scanner re-hashes. The index's own Lookup is already
// fail-soft, so a read error here also degrades to a miss rather than an error.
func (l *lazyReadOnlyIndex) Lookup(ctx context.Context, path worktree.RelPath) (worktree.IndexedEntry, bool, error) {
	idx := l.open(ctx)
	if idx == nil {
		// The open may have failed because ctx was cancelled/expired mid-scan; that is a
		// stop signal, not a missing index, so surface it rather than degrade to a miss
		// that would re-hash this path from disk. A genuine open failure is still a miss.
		if ctxErr := ctx.Err(); ctxErr != nil {
			return worktree.IndexedEntry{}, false, ctxErr
		}
		return worktree.IndexedEntry{}, false, nil
	}
	return idx.Lookup(ctx, path)
}

// Close closes the underlying index if one opened; an unused lazyReadOnlyIndex closes
// to a no-op.
func (l *lazyReadOnlyIndex) Close() error {
	if l.idx != nil {
		return l.idx.Close()
	}
	return nil
}

// osEnv reads the awa process environment. Only Lookup is needed: the child's
// environment is assembled from the effective allowlist, never inherited wholesale.
type osEnv struct{}

func (osEnv) Lookup(name string) (string, bool) { return os.LookupEnv(name) }

// realClock is the production clock.
type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

// envRequirementRefusal is run's exit-1 diagnostic for an unmet command environment
// requirement: an awa failure of an execution precondition, distinct from invalid
// configuration (4), invalid usage (2) and any child outcome. It names the declaration,
// its layer and the invocation it selected, then the failing names with their unset or
// empty state — bounded and escaped, never a value, and never the ambient names nobody
// declared. The remedy is the caller's environment, not argv or config values.
func envRequirementRefusal(r apprun.EnvRequirement, origin domainconfig.Layer) error {
	return genericErrorf("run refused before execution: run.required_env[%d] (%s) selects `%s` in cwd %s and requires nonempty caller values: %s\n"+
		"set them in the environment that starts awa (config holds names, never values); see `awa help privacy`",
		r.Index, requirementSource(origin), commandPreview(r.Argv), strconv.Quote(r.CWD), r.UnmetSummary(envNameText))
}

// requirementSource names the config layer a declaration came from for human text:
// "shared config", "local config", or the explicit "--config file".
func requirementSource(origin domainconfig.Layer) string {
	if origin == domainconfig.LayerConfig {
		return "--config file"
	}
	return origin.String() + " config"
}

// envNameText renders a configured environment variable name with the command escapes,
// so a control character in a name cannot reach the terminal.
func envNameText(name string) string { return commandText([]string{name}) }

// runCompleted states what a run had done when it returned with a failure, empty
// when nothing was: the stored record it replayed or wrote, and the command's own
// exit or signal, which the record keeps whatever awa exits with. operationFailed
// reports that the run's own operation failed rather than only a release or output
// delivery after it: a run without a confirmed record then says recording did not
// complete — an allocated id is not a stored run, and a failed publication need not
// have left nothing behind — while only a run that never meant to record (capture
// disabled) says that nothing was recorded. A command that started without an
// established outcome says only that. It names facts the Result carries, never ones
// read back from the error.
func runCompleted(res apprun.Result, operationFailed bool) string {
	switch {
	case res.RunID.IsZero() && res.Execution.StartedAt.IsZero():
		return ""
	case res.Status == runcache.CacheHit && !res.RunID.IsZero():
		return fmt.Sprintf("run %s was replayed from the cache with its recorded exit %d", res.RunID, res.ExitCode)
	case res.Execution.OutcomeUnavailable:
		// Only the start is known: no exit, completion or record is claimed.
		return "the command started, but its exit and completion are unknown; no run record is confirmed"
	}
	facts := []string{"the command ran and " + exitPhrase(res.Execution.Exit, res.ExitCode)}
	if res.Execution.Mutation.Changed() {
		facts = append(facts, "it changed observed project state")
	}
	switch {
	case !res.RunID.IsZero():
		recorded := fmt.Sprintf("run %s was recorded", res.RunID)
		if o := res.Execution.Output; o != nil && (o.Stdout.Truncated || o.Stderr.Truncated) {
			recorded += " with truncated output"
		}
		facts = append(facts, recorded)
	case operationFailed:
		facts = append(facts, "recording did not complete, so no run record is confirmed")
	default:
		facts = append(facts, "nothing was recorded")
	}
	return strings.Join(facts, "; ")
}

// exitPhrase states how the command's process ended: its exit code, or the signal
// that terminated it with the signal-derived code awa reports for it.
func exitPhrase(e runcache.ExitStatus, code int) string {
	if e.Kind == runcache.ExitSignaled {
		return fmt.Sprintf("was terminated by signal %s (exit %d)", e.Signal, code)
	}
	return fmt.Sprintf("exited %d", code)
}

// classifyRunError maps a run failure to the right exit code: an error the CLI already
// classified keeps its code; store corruption is exit 5, with the operator's choices
// added when it is a cached result that cannot be replayed; an ambiguous or invalid
// prefix is a usage error; an unknown id or key is not-found; an invalid config is a
// config error; a start failure or anything else is generic.
func classifyRunError(err error) error {
	if c := interruptError(err); c != nil {
		return c
	}
	if coded := lockErrorCode(err); coded != nil {
		return coded
	}
	// An error the CLI already classified (project discovery's not-found, for one)
	// keeps its code; only its wrapping context is added to the message.
	if coded, ok := errors.AsType[*codedError](err); ok {
		return &codedError{code: coded.code, msg: err.Error()}
	}
	if replay, ok := errors.AsType[*apprun.ReplayPayloadError](err); ok {
		return stateActionErrorf("%v\n%s", err, replayPayloadAction(replay.RunID))
	}
	switch {
	case errors.Is(err, runcache.ErrCorruptStore), errors.Is(err, errWorktreeIndexOpen):
		return stateActionErrorf("%v", err)
	case errors.Is(err, runcache.ErrAmbiguousPrefix):
		return usageErrorf("%v\nuse a longer id prefix", err)
	case errors.Is(err, runcache.ErrInvalidPrefix):
		return usageErrorf("%v", err)
	case errors.Is(err, runcache.ErrNotFound):
		return notFoundErrorf("%v", err)
	case errors.Is(err, runcache.ErrStartFailed):
		return genericErrorf("%v", err)
	}
	var conflict *apprun.ValidationConflictError
	if errors.As(err, &conflict) {
		switch conflict.Source {
		case apprun.ConflictCLI:
			return usageErrorf("%v", err)
		case apprun.ConflictConfig:
			return configErrorf("%v", err)
		}
	}
	var ve *domainconfig.ValidationError
	if errors.As(err, &ve) {
		return configErrorf("%v", err)
	}
	return genericErrorf("%v", err)
}

// replayPayloadAction is the operator guidance for a cache entry whose stored output
// failed verification when it was selected for replay. It states what did not happen,
// that --refresh executes afresh without repairing the old record, and that removing
// the record is a separate destructive choice. It is an instruction rather than a
// reconstructed command: rebuilding the invocation could change its argv, cwd,
// environment or overrides.
func replayPayloadAction(id runcache.RunID) string {
	return fmt.Sprintf("the cached result of run %s cannot be replayed: the wrapped command did not run and the record was left in place\n"+
		"to execute the command afresh, repeat the original invocation with --refresh; that bypasses replay but does not repair the old record\n"+
		"removing the record (awa run rm %s) is a separate destructive choice that --refresh does not need", id.Short(), id)
}

// --- JSON views ---

type runCacheDoc struct {
	Status string `json:"status"`
	Key    string `json:"key"`
	// Written reports whether this run wrote a new cache entry. It is true only for a
	// freshly stored miss; a hit replays an existing entry without writing, so it is
	// false even though a resolvable entry exists. Whether an entry is resolvable is
	// conveyed instead by run.id / cache.hit_run_id being present.
	Written bool `json:"written"`
	// Reason is the machine-stable explanation for a non-cacheable run (e.g.
	// "stdin-not-keyed", "capture-disabled", "skipped-inputs", "failed-not-cached").
	// It is empty — and omitted — for a cacheable run.
	Reason   string `json:"reason,omitempty"`
	HitRunID string `json:"hit_run_id,omitempty"`
	// Diagnosis is the bounded inline cache diagnosis: whether a nearest previous run
	// was found (available), that near-miss candidate (with its reason, score,
	// changed-path sample, and advisory hints), and structured follow-up command
	// suggestions. It is always present. available reports only whether a nearest
	// candidate exists; suggestions are independent and may be non-empty even when
	// available is false (a non-reusable run with no nearest still suggests run-explain
	// and run-compare). Only a cache hit reports available=false with empty suggestions.
	Diagnosis runDiagnosisDoc `json:"diagnosis"`
}

type runRunDoc struct {
	// ID is present whenever the run has a durable record resolvable by "run show": a
	// cache hit, or any recorded miss (reusable, record-only, mutating, or
	// unknown-post-state). Only a capture-disabled run — which records nothing — has
	// no id.
	ID       string   `json:"id,omitempty"`
	Command  []string `json:"command"`
	CWD      string   `json:"cwd"`
	ExitCode int      `json:"exit_code"`
	Signal   string   `json:"signal"`
	// ExitOrigin names who produced ExitCode/Signal. It is always "child" in a run
	// JSON envelope, because the envelope is only emitted for a wrapped-command
	// execution or a cache-hit replay. An awa-origin failure (bad config, corrupt
	// store, lock timeout) is reported through the awa error writer with an awa exit
	// code and never as this envelope — so a consumer can classify wrapper-vs-child
	// origin here rather than guessing from the numeric $? alone.
	ExitOrigin string `json:"exit_origin"`
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at"`
	DurationMs int64  `json:"duration_ms"`
	Cacheable  bool   `json:"cacheable"`
	// Recorded reports whether this run has a durable history record. Reuse is the
	// stable machine enum for that record's reuse classification (reusable,
	// non-reusable, record-only, unknown-post-state); it is present only when Recorded.
	Recorded bool   `json:"recorded"`
	Reuse    string `json:"reuse,omitempty"`
	// Mutation is the stable machine enum for the run mutation guard's outcome
	// (unobserved, unchanged, changed, scan-failed): whether observed project state
	// changed between the pre-run and post-run scans (writer not identified), stayed
	// unchanged, or could not be observed. A hit executes nothing, so it is
	// "unobserved". A changed run is never cacheable (cache.reason is "mutated-state").
	Mutation string `json:"mutation"`
}

type runInputsDoc struct {
	TreeHash       string               `json:"tree_hash"`
	TrustMode      string               `json:"trust_mode"`
	Scope          []string             `json:"scope"`
	SkippedCount   int                  `json:"skipped_count"`
	SkippedAllowed bool                 `json:"skipped_allowed"`
	Validation     *validationPolicyDoc `json:"validation,omitempty"`
}

type runStreamDoc struct {
	CapturedBytes int64 `json:"captured_bytes"`
	RetainedBytes int64 `json:"retained_bytes"`
	Truncated     bool  `json:"truncated"`
	OmittedBytes  int64 `json:"omitted_bytes"`
}

type runOutputsDoc struct {
	Stdout runStreamDoc `json:"stdout"`
	Stderr runStreamDoc `json:"stderr"`
}

// runDisplayDoc records the per-invocation display request. It describes only what
// was shown on the terminal; it never reflects what was captured or stored, which
// the cache and outputs fields convey. The full output remains inspectable via
// run.id with "run show".
type runDisplayDoc struct {
	Mode string `json:"mode"`
	// TailLines is the requested tail window, present only for mode "tail".
	TailLines int `json:"tail_lines,omitempty"`
	// Hidden is always true in this envelope: --json writes the machine document
	// and no child bytes, whatever human mode was requested. Mode carries the
	// requested mode as context, so it can read "full" while Hidden stays true.
	Hidden bool `json:"hidden"`
}

type runDoc struct {
	Cache   runCacheDoc   `json:"cache"`
	Run     runRunDoc     `json:"run"`
	Inputs  runInputsDoc  `json:"inputs"`
	Display runDisplayDoc `json:"display"`
	// Outputs is present only when the run's output was captured; a run with capture
	// disabled has no output metadata rather than a misleading zero-byte block.
	Outputs *runOutputsDoc `json:"outputs,omitempty"`
	// Diagnostics carries the run's latency diagnostics (diagnostics.performance[]),
	// present only when a known cause crossed the interactive threshold.
	Diagnostics *perfDiagnosticsDoc `json:"diagnostics,omitempty"`
	// Effect carries the effect-state non-reusable diagnosis (stable tokens + typed
	// actions), present only when the run was left non-reusable because its watched
	// generated-output state changed or could not be observed. It is the same object a
	// near-miss candidate carries; effectdiag.go owns the shape.
	Effect *effectDiagnosisDoc `json:"effect,omitempty"`
	// RecordEffectOmissions is present only for an explicit recording that omitted
	// directories from its effect observation.
	RecordEffectOmissions *recordEffectOmissionsDoc `json:"record_effect_omissions,omitempty"`
}

func runView(res apprun.Result, mode inspect.DisplayMode, diag apprun.RunInlineDiagnosis) runDoc {
	e := res.Execution
	// The run id is only meaningful — resolvable by "run show" — when an entry
	// exists: a hit reuses one, a stored miss just wrote one. Otherwise omit it.
	runID := ""
	hitID := ""
	if !res.RunID.IsZero() {
		runID = res.RunID.String()
		if res.Status == runcache.CacheHit {
			hitID = res.RunID.String()
		}
	}
	var outputs *runOutputsDoc
	if e.Output != nil {
		outputs = &runOutputsDoc{
			Stdout: streamView(e.Output.Stdout),
			Stderr: streamView(e.Output.Stderr),
		}
	}
	display := runDisplayDoc{Mode: mode.String(), Hidden: true}
	if mode.Kind() == inspect.DisplayTail {
		display.TailLines = mode.Tail().Lines()
	}
	return runDoc{
		Cache: runCacheDoc{Status: res.Status.String(), Key: res.Key.String(), Written: res.Written, Reason: e.Decision.Reason, HitRunID: hitID, Diagnosis: runDiagnosisView(res, diag)},
		Run: runRunDoc{
			ID:         runID,
			Command:    e.KeyInput.Command.Argv,
			CWD:        e.KeyInput.CWD.String(),
			ExitCode:   e.Exit.Code,
			Signal:     e.Exit.Signal,
			ExitOrigin: e.Exit.Origin().String(),
			StartedAt:  e.StartedAt.UTC().Format(time.RFC3339Nano),
			FinishedAt: e.FinishedAt.UTC().Format(time.RFC3339Nano),
			DurationMs: e.DurationMs(),
			Cacheable:  e.Decision.Cacheable,
			Recorded:   res.Recorded,
			Reuse:      reuseToken(res),
			Mutation:   e.Mutation.Outcome().String(),
		},
		Inputs: runInputsDoc{
			TreeHash:       e.KeyInput.InputTreeHash.String(),
			TrustMode:      e.KeyInput.TrustMode.String(),
			Scope:          e.KeyInput.IncludeScope,
			SkippedCount:   e.Skipped.Count,
			SkippedAllowed: e.Skipped.Allowed,
			Validation:     validationPolicyView(e.KeyInput.Validation, e.PostRunFacts),
		},
		Display:     display,
		Outputs:     outputs,
		Diagnostics: perfDiagnosticsView(res.Performance),
		Effect:      effectDiagnosisView(res.EffectDiagnosis, res.Execution.KeyInput.Command.Argv),

		RecordEffectOmissions: recordEffectOmissionsView(e.RecordEffectOmissions),
	}
}

func streamView(s apprun.StreamSummary) runStreamDoc {
	return runStreamDoc{
		CapturedBytes: s.CapturedBytes,
		RetainedBytes: s.RetainedBytes,
		Truncated:     s.Truncated,
		OmittedBytes:  s.OmittedBytes,
	}
}
