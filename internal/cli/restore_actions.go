package cli

import (
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

	domrestore "awarer/internal/domain/restore"
)

// restoreActions renders the follow-up commands a restore report suggests — apply,
// undo, inspect, and the optional checkpoint — so that each, pasted into the shell it
// was printed in, is a new invocation naming the same project, observation policy,
// source and selection.
//
// Three facts make that true. The selection is spelled as it was chosen: --all stays
// --all, and explicit paths are written relative to the invocation directory (absolute
// when it lies outside the project), because that is where the parser resolves them; printing the project-relative form would
// select a different path from a subdirectory. The global overrides that decide which
// project is opened and how it is observed — --root, --config, the trust mode — are
// carried verbatim, while output flags are not. And a command is printed only when it
// provably means that: each operand is read back through the same normalization the
// parser applies, and nothing a human report would have to escape is ever placed in a
// command line. When any of that fails the report gives an explicit instruction
// instead, never a command that would act on something else.
type restoreActions struct {
	// globals is the rendered " --root X --config Y --trust-mode Z" prefix, in that
	// order, holding only the overrides the invocation supplied.
	globals string
	// operands is the rendered " -- a b" suffix, empty for an --all selection.
	operands string
	all      bool
	// unfaithful says why no exact command can be printed; empty when one can.
	unfaithful string
	// windows selects the Windows argument rule (see buildRestoreActions).
	windows bool
	// globalsUnfaithful marks that the overrides themselves cannot be printed, which
	// rules out every suggestion, including ones that carry no selection.
	globalsUnfaithful bool
}

// newRestoreActions prepares the suggestions for one invocation. root is the
// project root the selection is relative to; cwd is the invocation directory, and
// cwdErr is the error from determining it, if any.
func newRestoreActions(opts GlobalOptions, root, cwd string, cwdErr error, sel domrestore.Selection) restoreActions {
	return buildRestoreActions(runtime.GOOS == "windows", opts, root, cwd, cwdErr, sel)
}

// buildRestoreActions is newRestoreActions for an explicit host convention, so both
// renderings are testable on any host.
//
// On Unix a variable argument is a POSIX shell word, single-quoted when it needs it.
// Windows has no single shell whose quoting awa could assume — cmd and PowerShell
// disagree — so there an argument is printed only when it needs no quoting in either,
// and anything else makes the command unprintable: the report then gives the
// instruction rather than a command one of those shells would misread.
func buildRestoreActions(windows bool, opts GlobalOptions, root, cwd string, cwdErr error, sel domrestore.Selection) restoreActions {
	a := restoreActions{all: sel.All(), windows: windows}

	var g strings.Builder
	addGlobal := func(flag, value string) {
		word, ok := a.word(value)
		if !ok {
			a.unfaithful = "an option value cannot be written as a copyable argument"
			a.globalsUnfaithful = true
		}
		g.WriteString(" " + flag + " " + word)
	}
	if opts.has(capRoot) {
		addGlobal("--root", opts.Root)
	}
	if opts.has(capConfig) {
		addGlobal("--config", opts.Config)
	}
	if opts.has(capTrustMode) {
		addGlobal("--trust-mode", trustModeToken(opts.TrustMode))
	}
	a.globals = g.String()

	if a.all || a.globalsUnfaithful {
		return a
	}
	if cwdErr != nil {
		a.unfaithful = "the current directory could not be determined"
		return a
	}
	// Inside the project an operand is written relative to the invocation directory,
	// the form a person would type there. From outside it (an explicit --root), the
	// absolute path is the one that still reads correctly and stays legible.
	inside := false
	if r, err := filepath.Rel(root, cwd); err == nil {
		r = filepath.ToSlash(r)
		inside = r != ".." && !strings.HasPrefix(r, "../")
	}
	ps := sel.Paths()
	quoted := make([]string, len(ps))
	for i, p := range ps {
		abs := filepath.Join(root, filepath.FromSlash(p.String()))
		rel := abs
		if inside {
			var err error
			if rel, err = filepath.Rel(cwd, abs); err != nil {
				a.unfaithful = "a selected path cannot be written relative to the current directory"
				return a
			}
		}
		rel = filepath.ToSlash(rel)
		if a.windows && strings.HasPrefix(rel, "-") {
			// Windows PowerShell 5.1 can split a flag-shaped word even after "--", so
			// such a name is spelled dot-relative; the read-back below proves that
			// spelling still selects the same path.
			rel = "./" + rel
		}
		back, isRoot, err := normalizePathOperand(root, cwd, rel)
		if err != nil || isRoot || !back.Equal(p) {
			a.unfaithful = "a selected path does not read back as itself from the current directory"
			return a
		}
		word, ok := a.word(rel)
		if !ok {
			a.unfaithful = "a selected path cannot be written as a copyable argument"
			return a
		}
		quoted[i] = word
	}
	a.operands = " -- " + strings.Join(quoted, " ")
	return a
}

// copyableText reports whether s can appear in a printed command exactly as it is:
// nothing the human-report boundary would escape (line breaks, other controls,
// bidirectional overrides, invalid UTF-8). Such text in a command line would either
// reach the terminal raw or be shown as something that is not the real argument.
func copyableText(s string) bool { return humanFieldText(s) == s }

// word renders one variable argument for this host's command line, or reports that
// it cannot be written exactly. Nothing the human-report boundary would escape is
// ever placed in a command.
func (a restoreActions) word(s string) (string, bool) {
	if !copyableText(s) {
		return "", false
	}
	if !a.windows {
		return shellOperand(s), true
	}
	return s, windowsPlainArg(s)
}

// windowsPlainArg reports whether s reaches a program unchanged when typed unquoted in
// both cmd and PowerShell: letters, digits and the path punctuation neither shell
// treats specially. A space, a quote, an expansion or escape character (% ! ^ $ `),
// an operator, a comma, an at sign or a brace does not qualify, and neither does a
// flag-shaped word (a leading "-"), which Windows PowerShell 5.1 may split.
func windowsPlainArg(s string) bool {
	if s == "" || strings.HasPrefix(s, "-") {
		return false
	}
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(`-_./\:`, r) {
			continue
		}
		return false
	}
	return true
}

// trustModeToken is the --trust-mode value that selects m.
func trustModeToken(m TrustMode) string {
	switch m {
	case TrustStrict:
		return "strict"
	case TrustFast:
		return "fast"
	default:
		return "normal"
	}
}

// restore renders "awa restore --apply" from ref with the invocation's selection, or
// an instruction when that command cannot be printed exactly.
func (a restoreActions) restore(ref string) string {
	if a.unfaithful != "" {
		return restoreInstruction(a.unfaithful, ref)
	}
	all := ""
	if a.all {
		all = " --all"
	}
	word, ok := a.word(ref)
	if !ok {
		return restoreInstruction(unprintableRef, ref)
	}
	return "awa restore" + a.globals + " --apply" + all + " " + word + a.operands
}

// inspect renders the comparison from ref to the current worktree over the same
// paths. It is evidence to review, not the restore's operation list, and it takes
// no --all: that is a restore selection, not a comparison filter.
func (a restoreActions) inspect(ref string) string {
	if a.unfaithful != "" {
		return inspectInstruction(a.unfaithful, ref)
	}
	word, ok := a.word(ref + "..now")
	if !ok {
		return inspectInstruction(unprintableRef, ref)
	}
	return "awa changes" + a.globals + " " + word + a.operands
}

// unprintableRef is why a command naming a source reference that cannot be written as
// an argument is not printed. Canonical references are plain tokens, so this guards
// the rule rather than an expected case.
const unprintableRef = "the source reference cannot be written as a copyable argument"

// restoreInstruction is what a report says instead of a restore command it cannot
// print exactly: the immutable source to name, and everything else to keep.
func restoreInstruction(why, ref string) string {
	return "not printed as a command (" + why + "); rerun the restore with --apply, naming " + ref +
		" as the source and keeping the same selection and any --root, --config or trust-mode option"
}

// inspectInstruction is restoreInstruction for the comparison.
func inspectInstruction(why, ref string) string {
	return "not printed as a command (" + why + "); compare " + ref +
		"..now over the same paths with awa changes, keeping any --root, --config or trust-mode option"
}

// checkpoint renders the optional "mark the current state first" command, which must
// open the same project under the same policy as the restore it precedes. It is
// empty when the overrides cannot be printed; the line is optional advice.
func (a restoreActions) checkpoint() string {
	if a.globalsUnfaithful {
		return ""
	}
	return "awa checkpoint" + a.globals + ` -m "before restore"`
}

// inspectable reports whether a comparison over this selection is useful evidence. A
// recovery observation proves only the paths its restore changed; compared across the
// whole worktree it would list every unrelated path as added.
func (a restoreActions) inspectable(b domrestore.Boundary) bool {
	return !a.all || !b.ScopeBounded
}
