package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"awarer/internal/app/status"
	"awarer/internal/domain/evidence"
)

// Every status next action is executable as written: no placeholder, no fabricated
// path, no invented message, and no request to run or explain an unnamed command.
func TestStatusNextActionsAreExecutable(t *testing.T) {
	type want struct {
		kind string
		argv []string
	}
	runs := status.RunCacheStatus{Recorded: 1, Populated: true}
	checkpoints := status.Subsystem{Recorded: 1, Populated: true}
	empty := status.Subsystem{State: string(evidence.TokenStoreEmpty)}
	corrupt := status.Result{
		Checkpoints:  status.Subsystem{State: string(evidence.TokenMetadataCorrupt), Unreadable: 1},
		Degradations: []status.DegradationView{{Component: "checkpoints", Detail: "1 unreadable checkpoint"}},
	}
	cases := []struct {
		name  string
		res   status.Result
		dirty bool
		runs  reviewRunsDoc
		want  []want
	}{
		{"no checkpoint, no runs", status.Result{Checkpoints: empty}, false, reviewRunsDoc{}, []want{
			{"create-checkpoint", []string{"awa", "checkpoint"}},
		}},
		// An unpopulated but unreadable store is not "no checkpoint yet".
		{"only unreadable checkpoints", corrupt, false, reviewRunsDoc{}, []want{
			{"doctor", []string{"awa", "doctor", "--json"}},
		}},
		{"no checkpoint, runs with nothing reusable", status.Result{Checkpoints: empty, RunCache: runs}, false, reviewRunsDoc{}, []want{
			{"create-checkpoint", []string{"awa", "checkpoint"}},
			{"gc-dry-run", []string{"awa", "gc", "--dry-run", "--json"}},
		}},
		{"dirty with near misses", status.Result{Checkpoints: checkpoints, RunCache: runs}, true, reviewRunsDoc{Near: 2}, []want{
			{"changes-stat", []string{"awa", "changes", "--stat"}},
			{"run-ls-near", []string{"awa", "run", "ls", "--near"}},
			{"log-recent-checkpoints", []string{"awa", "log", "-n", "5"}},
			{"gc-dry-run", []string{"awa", "gc", "--dry-run", "--json"}},
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			next := computeStatusNext(c.res, c.dirty, c.runs, statusFollowUps{})
			if len(next) != len(c.want) {
				t.Fatalf("next = %+v, want %d actions", next, len(c.want))
			}
			for i, n := range next {
				if n.Kind != c.want[i].kind || !slices.Equal(n.Argv, c.want[i].argv) {
					t.Errorf("next[%d] = %+v, want %s %v", i, n, c.want[i].kind, c.want[i].argv)
				}
				if !strings.HasPrefix(n.Display, strings.Join(n.Argv, " ")+" ") {
					t.Errorf("display %q does not print argv %v", n.Display, n.Argv)
				}
				for _, a := range n.Argv {
					if strings.ContainsAny(a, "<>") || strings.HasPrefix(a, "src") {
						t.Errorf("next[%d] argv %v carries a placeholder or fabricated path", i, n.Argv)
					}
				}
			}
		})
	}
}

// A supplied --root is carried by every action, verbatim in argv and quoted in the
// display; an override that cannot be written as a copyable argument suppresses every
// action (and inline hint) instead of printing one that would open another project.
func TestStatusFollowUpsCarryRoot(t *testing.T) {
	opts := GlobalOptions{Root: "my proj/sub"}
	opts.mark(capRoot)
	f := statusFollowUps{words: commandWords{}}
	f.argv, f.text, _ = f.words.overrides(opts)
	next := computeStatusNext(status.Result{Checkpoints: status.Subsystem{State: string(evidence.TokenStoreEmpty)}}, false, reviewRunsDoc{}, f)
	if len(next) != 1 || !slices.Equal(next[0].Argv, []string{"awa", "checkpoint", "--root", "my proj/sub"}) {
		t.Fatalf("next = %+v, want awa checkpoint --root <root>", next)
	}
	if !strings.HasPrefix(next[0].Display, "awa checkpoint --root 'my proj/sub' ") {
		t.Errorf("display = %q, want the quoted root", next[0].Display)
	}

	bad := GlobalOptions{Root: "a\nb"}
	bad.mark(capRoot)
	words := commandWords{}
	argv, text, ok := words.overrides(bad)
	fb := statusFollowUps{words: words, argv: argv, text: text, unfaithful: !ok}
	if next := computeStatusNext(status.Result{Checkpoints: status.Subsystem{Recorded: 1, Populated: true}}, true, reviewRunsDoc{Near: 1}, fb); next == nil || len(next) != 0 {
		t.Errorf("unprintable root: next = %#v, want an empty non-nil list", next)
	}
	if fb.inline([]string{"changes"}, fixed("--stat")...) != "" {
		t.Error("unprintable root still printed an inline hint")
	}

	// Windows prints only values neither cmd nor PowerShell would reinterpret, but awa's
	// own flags stay printable, and no "#" comment is appended to the copyable line.
	if _, _, ok := (commandWords{windows: true}).overrides(opts); ok {
		t.Error("a root with a space was printable on Windows")
	}
	plain := GlobalOptions{Root: `C:\work\proj`}
	plain.mark(capRoot)
	win := commandWords{windows: true}
	wargv, wtext, wok := win.overrides(plain)
	fw := statusFollowUps{words: win, argv: wargv, text: wtext, unfaithful: !wok}
	got := computeStatusNext(status.Result{Checkpoints: status.Subsystem{Recorded: 1, Populated: true}}, true, reviewRunsDoc{Near: 1}, fw)
	wantDisplays := []string{
		`awa changes --root C:\work\proj --stat`,
		`awa run ls --root C:\work\proj --near`,
		`awa log --root C:\work\proj -n 5`,
		`awa gc --root C:\work\proj --dry-run --json`,
	}
	if len(got) != len(wantDisplays) {
		t.Fatalf("Windows next = %+v, want %d actions", got, len(wantDisplays))
	}
	for i, n := range got {
		if n.Display != wantDisplays[i] || strings.Contains(n.Display, "#") {
			t.Errorf("Windows next[%d] display = %q, want %q", i, n.Display, wantDisplays[i])
		}
	}
	if h := fw.inline([]string{"run", "show"}, value("18f0f565f4f4"), cliWord{text: "--tail"}, cliWord{text: "50"}); h != `awa run show --root C:\work\proj 18f0f565f4f4 --tail 50` {
		t.Errorf("Windows history hint = %q", h)
	}
	if h := fw.inline([]string{"run", "show"}, value("a b")); h != "" {
		t.Errorf("Windows printed an unquotable value: %q", h)
	}
}

// End to end from a subdirectory with spaces: the actions name the real project via
// the supplied relative --root, human and JSON print the same lines, and the
// no-checkpoint human advice is the executable bare form.
func TestStatusActionsFromSubdirectoryWithRoot(t *testing.T) {
	root := initProject(t)
	sub := filepath.Join(root, "dir with space")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(sub)
	code, human, stderr := run("status", "--root", "..")
	if code != int(ExitSuccess) {
		t.Fatalf("status exit = %d: %s", code, stderr)
	}
	if !strings.Contains(human, "checkpoint:  none yet — create one with: awa checkpoint --root ..\n") {
		t.Errorf("human checkpoint advice:\n%s", human)
	}
	code, js, stderr := run("status", "--json", "--root", "..")
	if code != int(ExitSuccess) {
		t.Fatalf("status --json exit = %d: %s", code, stderr)
	}
	var env struct {
		Data struct {
			Review struct {
				Next []reviewNextDoc `json:"next"`
			} `json:"review"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(js), &env); err != nil {
		t.Fatalf("status --json: %v\n%s", err, js)
	}
	next := env.Data.Review.Next
	if len(next) != 1 || !slices.Equal(next[0].Argv, []string{"awa", "checkpoint", "--root", ".."}) {
		t.Fatalf("JSON next = %+v, want the rooted checkpoint action", next)
	}
	wantDisplay := "awa checkpoint --root .. # record a first checkpoint"
	if runtime.GOOS == "windows" {
		wantDisplay = "awa checkpoint --root .."
	}
	if next[0].Display != wantDisplay || !strings.Contains(human, "\n  "+next[0].Display+"\n") {
		t.Errorf("JSON display %q is not the human next line:\n%s", next[0].Display, human)
	}
	code, _, stderr = run("checkpoint", "--root", "..")
	if code != int(ExitSuccess) {
		t.Fatalf("copied awa checkpoint --root .. exit = %d: %s", code, stderr)
	}
}

// An empty argument in command position is a usage error before any dispatch — alone,
// after a global option, before a valid command and with --help — while empty command
// operands and wrapped argv keep their empty arguments and no command still means status.
func TestParseRejectsEmptyCommand(t *testing.T) {
	for _, argv := range [][]string{
		{""},
		{"--json", ""},
		{"--root", "x", "", "status"},
		{"", "checkpoint", "-m", "x"},
		{"", "--help"},
	} {
		_, err := parse(argv)
		ce, ok := err.(*codedError)
		if !ok || ce.Code() != ExitUsageError || !strings.Contains(ce.Error(), "empty command argument") {
			t.Errorf("parse(%q) = %v, want an empty-command usage error", argv, err)
		}
	}
	inv, err := parse([]string{"run", "--", "printf", "%s|", "", "a b"})
	if err != nil || !slices.Equal(inv.operands, []string{"printf", "%s|", "", "a b"}) {
		t.Errorf("wrapped argv = %q, %v; want the empty argument preserved", inv.operands, err)
	}
	inv, err = parse([]string{"changes", "", "--stat"})
	if err != nil || inv.command != "changes" || !slices.Equal(inv.args, []string{"", "--stat"}) {
		t.Errorf("command operands = %+v, %v; want the empty operand preserved", inv, err)
	}
	for _, argv := range [][]string{nil, {"--json"}, {"--root", "x"}} {
		if inv, err := parse(argv); err != nil || inv.command != "" {
			t.Errorf("parse(%q) = %+v, %v; want the no-command (status) default", argv, inv, err)
		}
	}
}

func TestEmptyCommandDispatchesNothing(t *testing.T) {
	root := initProject(t)
	code, stdout, stderr := run("--root", root, "", "checkpoint", "-m", "x")
	if code != int(ExitUsageError) || stdout != "" || !strings.Contains(stderr, "empty command argument") {
		t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	if entries, err := os.ReadDir(filepath.Join(root, ".awa", "checkpoints")); err == nil && len(entries) > 0 {
		t.Errorf("an empty command still created a checkpoint: %v", entries)
	}
}

// A path-shaped operand rejected as a range keeps its usage error and gains the "--"
// spelling, with the supplied overrides; a malformed range that is not path-shaped
// gets no hint.
func TestComparisonRangePathHint(t *testing.T) {
	for _, cmd := range []string{"changes", "diff"} {
		code, _, stderr := run(cmd, "../../a.txt")
		if code != int(ExitUsageError) || !strings.Contains(stderr, `invalid range "../../a.txt"`) ||
			!strings.Contains(stderr, `pass it after "--": awa `+cmd+" -- ../../a.txt") {
			t.Errorf("%s: exit = %d, stderr = %q", cmd, code, stderr)
		}
		// A value needing shell quoting is POSIX-quoted on Unix; Windows, with no
		// single shell to quote for, gives the instruction instead of a command.
		want := "awa " + cmd + " --root 'my proj' --trust-mode strict -- '../a b.txt'"
		if runtime.GOOS == "windows" {
			want = `pass it after "--" (awa ` + cmd + ` [range] -- <path>)`
		}
		code, _, stderr = run(cmd, "--root", "my proj", "--strict", "../a b.txt")
		if code != int(ExitUsageError) || !strings.Contains(stderr, want) {
			t.Errorf("%s with overrides: exit = %d, stderr = %q, want %q", cmd, code, stderr, want)
		}
		code, _, stderr = run(cmd, "a..b..c")
		if code != int(ExitUsageError) || strings.Contains(stderr, `after "--"`) {
			t.Errorf("%s non-path range: exit = %d, stderr = %q", cmd, code, stderr)
		}
	}
	if got := rangePathHint(commandWords{windows: true}, "diff", "../a b.txt", GlobalOptions{}); got != `to compare a path instead, pass it after "--" (awa diff [range] -- <path>)` {
		t.Errorf("Windows hint for an unquotable path = %q", got)
	}
	strict := GlobalOptions{TrustMode: TrustStrict}
	strict.mark(capTrustMode)
	if got := rangePathHint(commandWords{windows: true}, "diff", `..\a.txt`, strict); got != `to compare a path instead, pass it after "--": awa diff --trust-mode strict -- ..\a.txt` {
		t.Errorf("Windows hint for a plain path = %q", got)
	}
}

// A copied "--" path from a nested directory selects the intended change.
func TestComparisonPathAfterTerminatorFromNestedDir(t *testing.T) {
	root := checkpointProject(t)
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	deep := filepath.Join(root, "sub", "deep")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(deep)
	code, stdout, stderr := run("changes", "--name-only", "--", "../../a.txt")
	if code != int(ExitSuccess) || strings.TrimSpace(stdout) != "a.txt" {
		t.Errorf("changes -- ../../a.txt: exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
}

// --root naming a file says which option and path are wrong, keeping the generic code.
func TestRootNamingAFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows reports a file component as a missing path, not ENOTDIR")
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := run("status", "--root", file)
	if code != int(ExitGenericError) || !strings.Contains(stderr, "--root "+file+" is not a directory: pass the project root directory") {
		t.Errorf("exit = %d, stderr = %q", code, stderr)
	}
}

// An initialized store holding only unreadable checkpoints shows its degradation and
// the doctor diagnosis — never "none yet" or a first-checkpoint action — in both views.
func TestStatusUnreadableCheckpointsAreNotNoneYet(t *testing.T) {
	root := checkpointProject(t)
	dirs, err := os.ReadDir(filepath.Join(root, ".awa", "checkpoints"))
	if err != nil || len(dirs) != 1 {
		t.Fatalf("checkpoint dirs = %v, %v", dirs, err)
	}
	header := filepath.Join(root, ".awa", "checkpoints", dirs[0].Name(), "header.json")
	if err := os.Chmod(header, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(header, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, human, stderr := run("status", "--root", root)
	if code != int(ExitSuccess) {
		t.Fatalf("status exit = %d: %s", code, stderr)
	}
	if strings.Contains(human, "checkpoint:  none yet") || strings.Contains(human, "checkpoints: none yet") || strings.Contains(human, "awa checkpoint") ||
		!strings.Contains(human, "checkpoints: 0 readable") || !strings.Contains(human, "checkpoint:  unavailable") ||
		!strings.Contains(human, "awa doctor --root") || !strings.Contains(stderr, "warning:") {
		t.Errorf("human status for an unreadable store:\n%s\nstderr:\n%s", human, stderr)
	}
	code, js, stderr := run("status", "--json", "--root", root)
	if code != int(ExitSuccess) {
		t.Fatalf("status --json exit = %d: %s", code, stderr)
	}
	var env struct {
		Data struct {
			Review struct {
				Next    []reviewNextDoc `json:"next"`
				Partial bool            `json:"partial"`
			} `json:"review"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(js), &env); err != nil {
		t.Fatalf("status --json: %v\n%s", err, js)
	}
	var doctor bool
	for _, n := range env.Data.Review.Next {
		if n.Kind == "create-checkpoint" {
			t.Errorf("JSON offers a first checkpoint for an unreadable store: %+v", n)
		}
		if n.Kind == "doctor" {
			doctor = true
			if !strings.Contains(human, "\n  "+n.Display+"\n") {
				t.Errorf("human next lacks the JSON doctor line %q", n.Display)
			}
		}
	}
	if !doctor || !env.Data.Review.Partial {
		t.Errorf("JSON review = %+v, want partial with a doctor action", env.Data.Review)
	}
}
