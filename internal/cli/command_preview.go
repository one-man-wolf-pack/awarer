package cli

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// commandPreviewLimit bounds a human command preview, counted in runes of the rendered
// text, escapes and the elision marker included.
const commandPreviewLimit = 160

// commandPreviewElision marks a preview shortened for display. It is not ASCII "..."
// (which real argv such as "go test ./..." contains) and not the "[truncated]" marker
// of a stored output stream.
const commandPreviewElision = "…"

// commandPreview renders argv as a single bounded line for human scanning rows. Arguments
// are joined by single spaces like strings.Join, so an ordinary short command reads
// unchanged. Line breaks, other control characters, Unicode line separators, explicit
// bidirectional controls and invalid UTF-8 are written as visible escapes, so the preview
// never starts another report row, reaches the terminal as a control sequence, or carries
// a direction override or isolate into the rest of the row. Other format characters,
// such as a zero-width joiner, are printed unchanged. A command over the limit keeps a
// prefix of whole escapes and runes followed by commandPreviewElision.
//
// The preview is presentation only: it is not executable, not reversible, and never an
// input to storage, keys, filters or removal. commandText renders the whole command
// with the same escapes; exact argv stays in JSON.
func commandPreview(argv []string) string {
	var b strings.Builder
	count := 0 // runes written to b
	cut := 0   // byte length of the longest prefix that leaves room for the marker
	add := func(tok string, n int) bool {
		if count+n > commandPreviewLimit {
			return false
		}
		b.WriteString(tok)
		count += n
		if count <= commandPreviewLimit-1 {
			cut = b.Len()
		}
		return true
	}
	for i, arg := range argv {
		if i > 0 && !add(" ", 1) {
			return b.String()[:cut] + commandPreviewElision
		}
		for j := 0; j < len(arg); {
			r, size := utf8.DecodeRuneInString(arg[j:])
			tok := arg[j : j+size]
			n := 1
			if esc := commandEscape(r, size, arg[j]); esc != "" {
				tok, n = esc, len(esc) // escapes are ASCII
			}
			if !add(tok, n) {
				return b.String()[:cut] + commandPreviewElision
			}
			j += size
		}
	}
	return b.String()
}

// commandText renders the complete command for full inspection: run show metadata and
// run rm rows. It escapes exactly what commandPreview escapes, but has no limit and no
// elision, so every part of the command is shown. Like the preview it is for reading
// only: not a shell command, not reversible to argv, and never an input to storage,
// keys, filters or removal.
func commandText(argv []string) string {
	var b strings.Builder
	for i, arg := range argv {
		if i > 0 {
			b.WriteByte(' ')
		}
		writeHumanField(&b, arg, false)
	}
	return b.String()
}

// humanFieldText renders a structured human report field (path, cwd, checkpoint message,
// or diagnostic label) using the same visible escaping meaning as commandPreview and
// commandText: line breaks, other control characters, Unicode line separators, explicit
// bidirectional controls and invalid UTF-8 are written as visible escapes, while ordinary
// readable text and non-bidi Unicode format characters (such as ZWJ) stay unchanged.
//
// Presentation only: never pass the result back to storage, keys, filters, restore
// selections, or JSON.
func humanFieldText(s string) string {
	var b strings.Builder
	writeHumanField(&b, s, false)
	return b.String()
}

// quoteHumanField renders a human report field enclosed in double quotes using the same
// visible escaping policy as humanFieldText (preserving non-bidi Unicode formatting such
// as ZWJ), while also escaping internal double quotes (\") and literal backslashes (\\)
// so quotes, literal "\n" text, and actual line breaks stay visibly distinct.
func quoteHumanField(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	writeHumanField(&b, s, true)
	b.WriteByte('"')
	return b.String()
}

func writeHumanField(b *strings.Builder, s string, quoted bool) {
	for j := 0; j < len(s); {
		r, size := utf8.DecodeRuneInString(s[j:])
		switch {
		case quoted && r == '\\':
			b.WriteString(`\\`)
		case quoted && r == '"':
			b.WriteString(`\"`)
		default:
			if esc := commandEscape(r, size, s[j]); esc != "" {
				b.WriteString(esc)
			} else {
				b.WriteString(s[j : j+size])
			}
		}
		j += size
	}
}

// commandEscape returns the visible escape for a rune of a rendered command that must
// not reach the terminal as is, or "" when the rune is printed unchanged. It is the one
// classification behind commandPreview and commandText. first is the rune's first byte,
// used to name an invalid UTF-8 byte.
func commandEscape(r rune, size int, first byte) string {
	switch {
	case r == utf8.RuneError && size == 1:
		return fmt.Sprintf(`\x%02x`, first)
	case r == '\n':
		return `\n`
	case r == '\r':
		return `\r`
	case r == '\t':
		return `\t`
	case r < utf8.RuneSelf && unicode.IsControl(r):
		return fmt.Sprintf(`\x%02x`, r)
	case unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || unicode.Is(unicode.Bidi_Control, r):
		return fmt.Sprintf(`\u%04x`, r)
	}
	return ""
}
