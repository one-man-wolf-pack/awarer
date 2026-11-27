package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"awarer/internal/app/help"
)

// TestParse_RootSkillShortcut pins where the parser recognizes root "--skill": only
// before a command is named, where it selects help for the agents topic, and never
// after a command or "--".
func TestParse_RootSkillShortcut(t *testing.T) {
	tests := []struct {
		name         string
		argv         []string
		wantCommand  string
		wantArgs     []string
		wantOperands []string
	}{
		{name: "alone", argv: []string{"--skill"}, wantCommand: "help", wantArgs: []string{help.AgentsSlug}},
		{name: "second command becomes an extra argument", argv: []string{"--skill", "status"}, wantCommand: "help", wantArgs: []string{help.AgentsSlug, "status"}},
		{name: "after a command it is the command's token", argv: []string{"status", "--skill"}, wantCommand: "status", wantArgs: []string{"--skill"}},
		{name: "after help it is help's token", argv: []string{"help", "--skill"}, wantCommand: "help", wantArgs: []string{"--skill"}},
		{name: "after the terminator it is an operand", argv: []string{"run", "--", "helper", "--skill"}, wantCommand: "run", wantOperands: []string{"helper", "--skill"}},
		{name: "terminator before any command", argv: []string{"--", "--skill"}, wantOperands: []string{"--skill"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inv, err := parse(tt.argv)
			if err != nil {
				t.Fatalf("parse(%q): %v", tt.argv, err)
			}
			if inv.command != tt.wantCommand {
				t.Errorf("command = %q, want %q", inv.command, tt.wantCommand)
			}
			if strings.Join(inv.args, "\x00") != strings.Join(tt.wantArgs, "\x00") {
				t.Errorf("args = %q, want %q", inv.args, tt.wantArgs)
			}
			if len(inv.tail) != len(inv.args) {
				t.Errorf("tail has %d tokens for %d args", len(inv.tail), len(inv.args))
			}
			if strings.Join(inv.operands, "\x00") != strings.Join(tt.wantOperands, "\x00") {
				t.Errorf("operands = %q, want %q", inv.operands, tt.wantOperands)
			}
		})
	}
}

// TestRun_RootSkillMatchesAgentsHelp proves the shortcut serves the one agents page:
// stdout, stderr and exit equal "awa help agents" and its alias, and stdout is the
// exported agents document byte for byte.
func TestRun_RootSkillMatchesAgentsHelp(t *testing.T) {
	code, stdout, stderr := run("--skill")
	if code != int(ExitSuccess) || stdout == "" || stderr != "" {
		t.Fatalf("--skill: exit %d stdout %d bytes stderr %q, want success with clean stderr", code, len(stdout), stderr)
	}
	for _, argv := range [][]string{{"help", help.AgentsSlug}, {"help", "agent"}} {
		wantCode, wantOut, wantErr := run(argv...)
		if wantCode != code || wantOut != stdout || wantErr != stderr {
			t.Errorf("%q: exit %d stderr %q differs from --skill, or stdout differs", argv, wantCode, wantErr)
		}
	}

	var exported string
	for _, d := range mustBundle(t).Documents() {
		if d.Slug().String() == help.AgentsSlug {
			exported = string(d.Body())
		}
	}
	if exported == "" || exported != stdout {
		t.Errorf("--skill stdout differs from the exported agents document (%d vs %d bytes)", len(stdout), len(exported))
	}
}

// TestRun_RootSkillInvalidUsage proves the shortcut selects one page rather than
// modifying another operation: a value, operand, topic, second command, repeated or
// combined root shortcut, unsupported JSON or unaccepted global is usage exit 2 with
// empty stdout, and the other command is never run.
func TestRun_RootSkillInvalidUsage(t *testing.T) {
	tests := []struct {
		name    string
		argv    []string
		wantErr string
	}{
		{name: "inline value", argv: []string{"--skill=agents"}, wantErr: `flag "--skill" does not take a value`},
		{name: "inline empty", argv: []string{"--skill="}, wantErr: `flag "--skill" does not take a value`},
		{name: "operand", argv: []string{"--skill", "extra"}, wantErr: `"extra"`},
		{name: "topic", argv: []string{"--skill", "quickstart"}, wantErr: `"quickstart"`},
		{name: "same topic", argv: []string{"--skill", "agents"}, wantErr: `"agents"`},
		{name: "second command", argv: []string{"--skill", "status"}, wantErr: `"status"`},
		{name: "terminator operand", argv: []string{"--skill", "--", "extra"}, wantErr: `"extra"`},
		{name: "repeated", argv: []string{"--skill", "--skill"}, wantErr: `"--skill"`},
		{name: "version after", argv: []string{"--skill", "--version"}, wantErr: `"--version"`},
		{name: "version before", argv: []string{"--version", "--skill"}, wantErr: `unknown flag "--skill" for version`},
		{name: "json after", argv: []string{"--skill", "--json"}, wantErr: "--json"},
		{name: "json before", argv: []string{"--json", "--skill"}, wantErr: "--json"},
		{name: "unaccepted global", argv: []string{"--skill", "--root", "/nonexistent"}, wantErr: "--root"},
		{name: "bad global value", argv: []string{"--skill", "--trust-mode", "bogus"}, wantErr: `invalid --trust-mode value`},
		{name: "after a command", argv: []string{"status", "--skill"}, wantErr: `"--skill"`},
		{name: "after help topic", argv: []string{"help", "agents", "--skill"}, wantErr: `"--skill"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// An empty, undiscoverable cwd: "status" would fail as not-found (exit 3),
			// so a usage exit also proves the second command was not run.
			t.Chdir(t.TempDir())
			code, stdout, stderr := run(tt.argv...)

			if code != int(ExitUsageError) {
				t.Errorf("exit = %d, want %d (stderr %q)", code, ExitUsageError, stderr)
			}
			if !strings.Contains(stderr, tt.wantErr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr, tt.wantErr)
			}
			if stdout != "" {
				t.Errorf("stdout = %q, want empty", stdout)
			}
		})
	}
}

// TestRun_RootSkillJSONMatchesHelp proves JSON rejection is help's own capability
// check, not a new envelope or a shortcut-specific message.
func TestRun_RootSkillJSONMatchesHelp(t *testing.T) {
	_, _, want := run("help", help.AgentsSlug, "--json")
	if _, _, got := run("--skill", "--json"); got != want {
		t.Errorf("--skill --json stderr = %q, want help's %q", got, want)
	}
}

// TestRun_RootSkillHelp keeps the informational-shortcut behavior: "--help" with the
// shortcut, in either order, is the terse help-command page; root help advertises
// the shortcut as a root synopsis, not as a global option every command accepts.
func TestRun_RootSkillHelp(t *testing.T) {
	_, want, _ := run("help", "--help")
	for _, argv := range [][]string{{"--skill", "--help"}, {"--help", "--skill"}} {
		code, stdout, stderr := run(argv...)
		if code != int(ExitSuccess) || stdout != want {
			t.Errorf("%q: exit %d stdout %q stderr %q, want help --help output %q", argv, code, stdout, stderr, want)
		}
	}
	if !strings.Contains(want, "  awa --skill\n") {
		t.Errorf("help --help = %q, want the root shortcut synopsis", want)
	}

	_, root, _ := run("--help")
	usage, globals, ok := strings.Cut(root, "global options:")
	if !ok {
		t.Fatalf("root help has no global options section:\n%s", root)
	}
	if !strings.Contains(usage, "  awa --skill\n") {
		t.Errorf("root help usage = %q, want the root shortcut synopsis", usage)
	}
	if strings.Contains(globals, "--skill  ") || strings.Contains(globals, "  --skill") {
		t.Errorf("root help lists --skill as a global option:\n%s", globals)
	}
	for _, c := range newRouter().commands {
		if c.name != "help" && strings.Contains(strings.Join(c.help.usage, "\n"), "--skill") {
			t.Errorf("command %q advertises --skill", c.name)
		}
	}
}

// TestRun_RootSkillOutsideProject proves the shortcut needs no project and creates
// nothing.
func TestRun_RootSkillOutsideProject(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	code, stdout, stderr := run("--skill")
	if code != int(ExitSuccess) || stdout == "" || stderr != "" {
		t.Fatalf("exit = %d stdout %d bytes stderr %q, want clean success", code, len(stdout), stderr)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("cwd gained %d entries (first %q), want none", len(entries), entries[0].Name())
	}
}

// TestRun_RootSkillIgnoresMalformedProjectConfig runs the shortcut inside a recognized
// project whose shared or private config is malformed: a control proves the bad
// config is discovered by an ordinary command, while the shortcut still answers like
// "awa help agents" and leaves .awa/ untouched.
func TestRun_RootSkillIgnoresMalformedProjectConfig(t *testing.T) {
	_, want, _ := run("help", help.AgentsSlug)

	for _, layer := range []string{"awa.toml", ".awa/config.toml"} {
		t.Run(layer, func(t *testing.T) {
			root := initProject(t)
			writeFile(t, root, layer, "[run\nnot toml")
			t.Chdir(root)

			if code, _, stderr := run("status"); code != int(ExitConfigError) {
				t.Fatalf("control: status exit = %d (stderr %q), want config error %d", code, stderr, ExitConfigError)
			}
			before := snapshotTree(t, filepath.Join(root, ".awa"))

			code, stdout, stderr := run("--skill")
			if code != int(ExitSuccess) || stdout != want || stderr != "" {
				t.Errorf("--skill: exit %d stderr %q, stdout equal to help agents = %v", code, stderr, stdout == want)
			}

			if after := snapshotTree(t, filepath.Join(root, ".awa")); after != before {
				t.Errorf(".awa/ changed under the shortcut:\nbefore:\n%s\nafter:\n%s", before, after)
			}
		})
	}
}
