package cli

import (
	"runtime"
	"strings"
	"unicode/utf8"
)

// commandWords is one host's rule for writing variable arguments into a command line
// awa prints for the user to copy: restore follow-ups, status next actions and usage
// hints all render through it, so a printed command means the same thing everywhere.
//
// On Unix a variable argument is a POSIX shell word, single-quoted when it needs it.
// Windows has no single shell whose quoting awa could assume — cmd and PowerShell
// disagree — so there an argument is printed only when it needs no quoting in either.
type commandWords struct{ windows bool }

// hostCommandWords is the rule for the host awa runs on.
func hostCommandWords() commandWords { return commandWords{windows: runtime.GOOS == "windows"} }

// word renders one variable argument, or reports that it cannot be written exactly.
// Nothing the human-report boundary would escape is ever placed in a command.
func (c commandWords) word(s string) (string, bool) {
	if !copyableText(s) {
		return "", false
	}
	if !c.windows {
		return shellOperand(s), true
	}
	return s, windowsPlainArg(s)
}

// overrides renders the global options that decide which project a follow-up opens
// and how it is observed — --root, --config and the trust mode, in that order and only
// when the invocation supplied them — as argv tokens and as the matching printed text
// (each token preceded by a space). Output flags are never carried. ok is false when a
// value cannot be written as a copyable argument; the display is then incomplete and
// must not be printed as a command.
func (c commandWords) overrides(opts GlobalOptions) (argv []string, display string, ok bool) {
	ok = true
	var b strings.Builder
	add := func(flag, value string) {
		w, wok := c.word(value)
		if !wok {
			ok = false
		}
		argv = append(argv, flag, value)
		b.WriteString(" " + flag + " " + w)
	}
	if opts.has(capRoot) {
		add("--root", opts.Root)
	}
	if opts.has(capConfig) {
		add("--config", opts.Config)
	}
	if opts.has(capTrustMode) {
		add("--trust-mode", trustModeToken(opts.TrustMode))
	}
	return argv, b.String(), ok
}

// statusFollowUps renders the commands the status dashboard suggests so that each,
// copied from the invocation directory, opens the same project status read. status
// honors only --root among the project/observation overrides, so that is the one a
// follow-up can need; it goes right after the command words, as restore's follow-ups
// place theirs. The zero value suggests commands with no overrides.
type statusFollowUps struct {
	words commandWords
	argv  []string
	text  string
	// unfaithful marks an override that cannot be written as a copyable argument: no
	// command is suggested then, in either the typed actions or the human dashboard,
	// rather than one that would open another project.
	unfaithful bool
}

func newStatusFollowUps(opts GlobalOptions) statusFollowUps {
	words := hostCommandWords()
	argv, text, ok := words.overrides(opts)
	return statusFollowUps{words: words, argv: argv, text: text, unfaithful: !ok}
}

// statusNextCommentColumn is where a next line's "# hint" starts, so the comments
// line up; a longer command keeps one separating space.
const statusNextCommentColumn = 23

// cliWord is one token after the command words of a suggested command. Fixed syntax —
// awa's own flags and literal operands such as "--stat" or "5" — is printed as is on
// every host; only a value (an id, a path) goes through the host's quoting rule.
type cliWord struct {
	text  string
	value bool
}

// fixed is awa-owned syntax, printed verbatim.
func fixed(ws ...string) []cliWord {
	out := make([]cliWord, len(ws))
	for i, w := range ws {
		out[i] = cliWord{text: w}
	}
	return out
}

// value is a variable operand, printed only when the host can write it exactly.
func value(s string) cliWord { return cliWord{text: s, value: true} }

// command returns the argv and printed form of "awa <cmd...> <overrides> <args...>",
// or ok false when a value cannot be printed faithfully.
func (f statusFollowUps) command(cmd []string, args ...cliWord) (argv []string, display string, ok bool) {
	if f.unfaithful {
		return nil, "", false
	}
	argv = append(append([]string{"awa"}, cmd...), f.argv...)
	var b strings.Builder
	b.WriteString("awa")
	for _, c := range cmd {
		b.WriteString(" " + c)
	}
	b.WriteString(f.text)
	for _, a := range args {
		w := a.text
		if a.value {
			var wok bool
			if w, wok = f.words.word(a.text); !wok {
				return nil, "", false
			}
		}
		argv = append(argv, a.text)
		b.WriteString(" " + w)
	}
	return argv, b.String(), true
}

// inline is the printed command for a human dashboard hint, empty when it cannot be
// printed faithfully (the caller then omits the hint).
func (f statusFollowUps) inline(cmd []string, args ...cliWord) string {
	_, display, _ := f.command(cmd, args...)
	return display
}

// action is one typed next action with its human line. On Unix the line carries an
// aligned "# hint", which POSIX shells read as a comment. Windows has no comment
// syntax cmd would honor on a pasted line — "#" and what follows would reach awa as
// arguments — so there the line is the bare command.
func (f statusFollowUps) action(kind, reason, comment string, cmd []string, args ...cliWord) (reviewNextDoc, bool) {
	argv, display, ok := f.command(cmd, args...)
	if !ok {
		return reviewNextDoc{}, false
	}
	if comment != "" && !f.words.windows {
		display += strings.Repeat(" ", max(1, statusNextCommentColumn-utf8.RuneCountInString(display))) + "# " + comment
	}
	return reviewNextDoc{Kind: kind, Reason: reason, Argv: argv, Display: display}, true
}
