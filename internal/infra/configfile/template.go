package configfile

import (
	"fmt"
	"strings"

	toml "github.com/pelletier/go-toml/v2"

	"awarer/internal/domain/configref"
)

// strictTemplate is the minimal config.toml awa init writes for the strict
// profile. The default profile writes no config at all — an absent file means
// "use the product defaults" — so the only thing a generated config needs to
// carry is the one override that defines the profile. The full field reference
// lives in the binary (`awa help config`), not in every initialized project.
const strictTemplate = `# awa project configuration (strict profile).
# Absent or empty config means product defaults; this file carries only overrides.
# Run 'awa help config' for the full configuration reference.

[hashing]
trust_mode = "strict"
`

// StrictTOML returns the config.toml bytes for the strict profile, which carries
// only the trust_mode override on top of the product defaults.
func StrictTOML() []byte {
	return []byte(strictTemplate)
}

// Template renders the annotated config scaffold printed by `awa config template`
// and written by `awa config init`. Every ordinary key is shown COMMENTED OUT at its
// default, so an untouched file sets nothing and uncommenting one line on its own
// overrides exactly that key in the layer the file is. The commented assignment is
// encoded by the TOML library from the reference's typed default, so an enum, size,
// duration, or "off" is a TOML string and an int, bool, or list keeps its own type —
// the line decodes as the value it documents. An array-of-tables key shows its
// empty default the same way (assigning it clears lower-layer entries); its
// nonempty form is the section example's whole [[table]] blocks.
//
// The long-form prose reference is configref.MarkdownReference; this is the
// terse, machine-writable artifact rendered from the same model.
func Template() ([]byte, error) {
	var b strings.Builder
	b.WriteString("# awa configuration template.\n")
	b.WriteString("#\n")
	b.WriteString("# An absent or empty config means product defaults; a config file carries only\n")
	b.WriteString("# overrides, so this file as generated sets nothing. Each `# key = value` line\n")
	b.WriteString("# below is a key commented out at its default: uncomment that one line under\n")
	b.WriteString("# its [section] and change the value to override it in this layer. A list\n")
	b.WriteString("# replaces the lower layer's whole list, and [] clears it. Blocks marked\n")
	b.WriteString("# \"Example\" are illustrative tables, not defaults.\n")
	b.WriteString("#\n")
	b.WriteString("# Shared vs local: commit this as awa.toml at the project root to share policy\n")
	b.WriteString("# with everyone; keep private overrides in .awa/config.toml (ignored). See\n")
	b.WriteString("# `awa help config` for the full precedence and reference.\n")
	for _, s := range configref.Sections() {
		b.WriteString("\n[")
		b.WriteString(s.Name)
		b.WriteString("]\n")
		if s.Intro != "" {
			writeWrappedComment(&b, s.Intro, "# ")
		}
		for _, f := range s.Fields {
			fmt.Fprintf(&b, "# %s (%s) — %s\n", f.Key, f.Type, f.Summary)
			line, err := toml.Marshal(map[string]any{f.Key: f.Default.TOML()})
			if err != nil {
				return nil, fmt.Errorf("rendering [%s].%s default: %w", s.Name, f.Key, err)
			}
			b.WriteString("# ")
			b.Write(line)
			if f.Default.DeclaredByTables() {
				fmt.Fprintf(&b, "# Nonempty %s entries are [[%s.%s]] tables (see the example below). In one layer use either %s = [] (which clears lower-layer entries) or those tables, not both.\n", f.Key, s.Name, f.Key, f.Key)
			}
		}
		if s.Example != "" {
			writeWrappedComment(&b, "Example tables below are illustrations, not defaults. To use one, uncomment a whole block, header included, together with the nested [[...]] blocks that follow it (a nested block cannot stand alone), and adapt it; in an overriding layer the tables replace every lower-layer entry of that kind.", "# ")
			b.WriteString("# Example:\n")
			for _, line := range strings.Split(strings.TrimSuffix(s.Example, "\n"), "\n") {
				b.WriteString("# " + line + "\n")
			}
		}
	}
	return []byte(b.String()), nil
}

// writeWrappedComment writes text wrapped to a comfortable width, prefixing every
// line with prefix. It keeps template output readable without embedding hard
// newlines in the reference summaries.
func writeWrappedComment(b *strings.Builder, text, prefix string) {
	const width = 74
	words := strings.Fields(text)
	line := prefix
	for _, w := range words {
		if len(line) > len(prefix) && len(line)+1+len(w) > width {
			b.WriteString(strings.TrimRight(line, " "))
			b.WriteString("\n")
			line = prefix
		}
		if len(line) > len(prefix) {
			line += " "
		}
		line += w
	}
	if strings.TrimSpace(line) != "" {
		b.WriteString(strings.TrimRight(line, " "))
		b.WriteString("\n")
	}
}
