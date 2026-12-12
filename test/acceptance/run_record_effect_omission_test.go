package acceptance

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The 10f fixture: build/ is excluded from inputs through ordinary run policy (the
// option is not an input exclusion), stays a watched effect root, and holds the
// omitted build/gen the artifact-producing helper appends to.
const omissionRunConfig = "[run]\nextra_excludes = [\"build/\"]\n"

type omissionDoc struct {
	Recording string   `json:"recording"`
	Scope     string   `json:"scope"`
	Dirs      []string `json:"dirs"`
}

type omissionRunDoc struct {
	Data struct {
		Cache struct {
			Status    string `json:"status"`
			Written   bool   `json:"written"`
			Diagnosis struct {
				Available   bool             `json:"available"`
				Nearest     *json.RawMessage `json:"nearest"`
				Suggestions []struct {
					Kind string `json:"kind"`
				} `json:"suggestions"`
			} `json:"diagnosis"`
		} `json:"cache"`
		Run struct {
			ID    string `json:"id"`
			Reuse string `json:"reuse"`
		} `json:"run"`
		Inputs struct {
			Validation *struct {
				UnobservedDirs []string `json:"unobserved_dirs"`
			} `json:"validation"`
		} `json:"inputs"`
		RecordEffectOmissions *omissionDoc `json:"record_effect_omissions"`
	} `json:"data"`
}

func decodeOmissionRun(t *testing.T, stdout string) omissionRunDoc {
	t.Helper()
	var doc omissionRunDoc
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("decode run document: %v\n%s", err, stdout)
	}
	return doc
}

func omissionProject(t *testing.T) (root, bin string) {
	t.Helper()
	root = initProject(t)
	writeProjectConfig(t, root, omissionRunConfig)
	write(t, root, "src.txt", "v1")
	write(t, root, "build/keep.txt", "x")
	if err := os.MkdirAll(filepath.Join(root, "build", "gen"), 0o755); err != nil {
		t.Fatal(err)
	}
	return root, helper(t)
}

func TestRecordEffectOmissionExecutesRecordsAndNeverSeedsReplay(t *testing.T) {
	root, h := omissionProject(t)
	produce := []string{h, "-append", "build/gen/artifact.log", "-out", "built"}

	var ids []string
	for i := range 2 {
		args := append([]string{"run", "--record", "--record-skip-effect-dir", "build/gen", "--stdin", "null", "--json", "--"}, produce...)
		code, stdout, stderr := awa(t, root, args...)
		if code != 0 {
			t.Fatalf("recording %d exit = %d, stderr = %q", i, code, stderr)
		}
		doc := decodeOmissionRun(t, stdout).Data
		if doc.Cache.Status == "hit" || doc.Cache.Written || doc.Run.Reuse != "record-only" || doc.Run.ID == "" {
			t.Fatalf("recording %d = %+v, want a fresh record-only execution", i, doc)
		}
		om := doc.RecordEffectOmissions
		if om == nil || om.Recording != "record-only" || om.Scope != "effect-only" || !slices.Equal(om.Dirs, []string{"build/gen"}) {
			t.Fatalf("recording %d omission disclosure = %+v", i, om)
		}
		if doc.Inputs.Validation != nil {
			t.Fatal("a recording-only omission was disclosed as a validation policy")
		}
		if d := doc.Cache.Diagnosis; d.Available || d.Nearest != nil {
			t.Fatalf("recording %d carries an inline cross-run comparison: %+v", i, d)
		}
		for _, sg := range doc.Cache.Diagnosis.Suggestions {
			if sg.Kind == "run-explain" || sg.Kind == "run-ls-near" {
				t.Fatalf("recording %d suggests cache-miss advice: %+v", i, doc.Cache.Diagnosis.Suggestions)
			}
		}
		ids = append(ids, doc.Run.ID)
	}
	if ids[0] == ids[1] {
		t.Fatal("two recordings share one record")
	}
	if got := readAt(t, root, "build/gen/artifact.log"); got != "ran\nran\n" {
		t.Fatalf("artifact log = %q, want two real executions", got)
	}

	// A later ordinary request observes build/gen normally: with no independent entry it
	// executes, and its own append changes the watched state, so it cannot be a hit.
	code, _, stderr := awa(t, root, append([]string{"run", "--stdin", "null", "--"}, produce...)...)
	if code != 0 || isHit(stderr) {
		t.Fatalf("ordinary run exit = %d hit=%v, stderr = %q", code, isHit(stderr), stderr)
	}
	if strings.Contains(stderr, "\nomitted:") || strings.HasPrefix(stderr, "omitted:") {
		t.Errorf("an ordinary run disclosed an omission it did not make: %q", stderr)
	}
	if got := readAt(t, root, "build/gen/artifact.log"); got != "ran\nran\nran\n" {
		t.Fatalf("artifact log = %q, want the ordinary request executed", got)
	}

	// Human disclosure of the stored record, after the configuration changed.
	writeProjectConfig(t, root, omissionRunConfig+"env_allowlist = [\"AWA_I050_UNUSED\"]\n")
	code, stdout, stderr := awa(t, root, "run", "show", ids[1], "--meta")
	if code != 0 || !strings.Contains(stdout, "omitted:   effect observation skipped for this recording (record-only, effect-only): build/gen; input scope unchanged") {
		t.Fatalf("run show exit = %d\n%s\n%s", code, stdout, stderr)
	}
	code, stdout, stderr = awa(t, root, "run", "show", ids[1], "--json")
	var show struct {
		Data struct {
			RecordEffectOmissions *omissionDoc `json:"record_effect_omissions"`
			Reuse                 struct {
				State string `json:"state"`
			} `json:"reuse"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &show); code != 0 || err != nil {
		t.Fatalf("run show --json exit = %d err = %v\n%s", code, err, stderr)
	}
	if om := show.Data.RecordEffectOmissions; om == nil || !slices.Equal(om.Dirs, []string{"build/gen"}) || show.Data.Reuse.State != "record-only" {
		t.Fatalf("stored disclosure = %+v reuse = %q", om, show.Data.Reuse.State)
	}
}

func TestRecordEffectOmissionLeavesAnIndependentEntryEligible(t *testing.T) {
	root, h := omissionProject(t)
	cmd := []string{h, "-out", "built"}
	ordinary := append([]string{"run", "--stdin", "null", "--json", "--"}, cmd...)

	code, stdout, stderr := awa(t, root, ordinary...)
	first := decodeOmissionRun(t, stdout).Data
	if code != 0 || !first.Cache.Written {
		t.Fatalf("control entry exit = %d written = %v, stderr = %q", code, first.Cache.Written, stderr)
	}
	code, stdout, stderr = awa(t, root, append([]string{"run", "--record", "--record-skip-effect-dir", "build/gen", "--stdin", "null", "--json", "--"}, cmd...)...)
	rec := decodeOmissionRun(t, stdout).Data
	if code != 0 || rec.Cache.Status == "hit" || rec.Run.ID == first.Run.ID {
		t.Fatalf("recording exit = %d doc = %+v, stderr = %q", code, rec, stderr)
	}
	code, stdout, stderr = awa(t, root, ordinary...)
	again := decodeOmissionRun(t, stdout).Data
	if code != 0 || again.Cache.Status != "hit" || again.Run.ID != first.Run.ID {
		t.Fatalf("the independent entry lost eligibility: exit = %d doc = %+v, stderr = %q", code, again, stderr)
	}
}

func TestRecordEffectOmissionUsageRefusalsPrecedeWork(t *testing.T) {
	root, h := omissionProject(t)
	before := runLogCount(t, root, os.Environ())
	marker := filepath.Join(root, "build", "gen", "touched")
	child := []string{"--", h, "-append", "build/gen/touched"}
	cases := map[string][]string{
		"without --record":     {"run", "--record-skip-effect-dir", "build/gen"},
		"with --no-cache only": {"run", "--no-cache", "--record-skip-effect-dir", "build/gen"},
		"missing operand":      {"run", "--record", "--record-skip-effect-dir"},
		"empty operand":        {"run", "--record", "--record-skip-effect-dir="},
		"project root":         {"run", "--record", "--record-skip-effect-dir", "."},
		"escape":               {"run", "--record", "--record-skip-effect-dir", "../elsewhere"},
		"protected .git":       {"run", "--record", "--record-skip-effect-dir", ".git"},
		"protected .awa":       {"run", "--record", "--record-skip-effect-dir", ".awa/runs"},
		"explain":              {"run", "explain", "--record-skip-effect-dir", "build/gen"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			full := append(slices.Clone(args), child...)
			if name == "missing operand" {
				full = args // the operand is missing before the wrapped command
			}
			code, _, stderr := awa(t, root, full...)
			if code != 2 {
				t.Fatalf("exit = %d, want usage 2; stderr = %q", code, stderr)
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatalf("the child ran before the refusal: %v", err)
			}
		})
	}
	if after := runLogCount(t, root, os.Environ()); after != before {
		t.Fatalf("refused invocations left %d new record(s)", after-before)
	}
}

func TestRecordEffectOmissionOperandsResolveFromTheInvocationDirectory(t *testing.T) {
	root, h := omissionProject(t)
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := awa(t, sub, "run", "--record",
		"--record-skip-effect-dir", "../build/gen",
		"--record-skip-effect-dir", "../build/./gen/",
		"--record-skip-effect-dir", filepath.Join(root, "build", "gen"),
		"--record-skip-effect-dir", "gen",
		"--cwd", "..", "--stdin", "null", "--json", "--", h, "-out", "built")
	if code != 0 {
		t.Fatalf("exit = %d, stderr = %q", code, stderr)
	}
	om := decodeOmissionRun(t, stdout).Data.RecordEffectOmissions
	if om == nil || !slices.Equal(om.Dirs, []string{"build/gen", "sub/gen"}) {
		t.Fatalf("omissions = %+v, want equivalent operands collapsed and resolved from the invocation cwd, not --cwd", om)
	}
}

func TestRecordEffectOmissionComposesWithValidationAndInputs(t *testing.T) {
	root, h := omissionProject(t)
	hq := strings.ReplaceAll(h, `\`, `\\`)
	write(t, root, "awa.toml", "[[run.validation]]\nname = \"check\"\nargv = [\""+hq+"\", \"-out\", \"built\"]\ncwd = \".\"\nunobserved_dirs = [\"build/val\"]\n")
	base := []string{"run", "--record", "--record-skip-effect-dir", "build/gen", "--stdin", "null", "--json"}
	cmd := []string{"--", h, "-out", "built"}

	code, stdout, stderr := awa(t, root, append(append(slices.Clone(base), "--include", "build/gen/input.txt"), cmd...)...)
	if code != 0 {
		t.Fatalf("an input inside an effect-only omission was refused: exit = %d, stderr = %q", code, stderr)
	}
	doc := decodeOmissionRun(t, stdout).Data
	if doc.Inputs.Validation == nil || !slices.Equal(doc.Inputs.Validation.UnobservedDirs, []string{"build/val"}) {
		t.Fatalf("validation disclosure = %+v, want its own directory only", doc.Inputs.Validation)
	}
	if om := doc.RecordEffectOmissions; om == nil || !slices.Equal(om.Dirs, []string{"build/gen"}) {
		t.Fatalf("omission disclosure = %+v, want its own directory only", om)
	}

	code, _, stderr = awa(t, root, append(append(slices.Clone(base), "--include", "build/val/input.txt"), cmd...)...)
	if code != 2 || !strings.Contains(stderr, "validation policy") {
		t.Fatalf("only validation may waive inputs: exit = %d, stderr = %q", code, stderr)
	}
}

func TestStoredExplainDisclosesTheHistoricalOmissionSeparately(t *testing.T) {
	root, h := omissionProject(t)
	cmd := []string{"--", h, "-append", "build/gen/artifact.log", "-out", "built"}
	if code, _, stderr := awa(t, root, append([]string{"run", "--record", "--record-skip-effect-dir", "build/gen", "--stdin", "null"}, cmd...)...); code != 0 {
		t.Fatalf("recording exit = %d, stderr = %q", code, stderr)
	}
	writeProjectConfig(t, root, omissionRunConfig+"env_allowlist = [\"AWA_I050_UNUSED\"]\n")

	code, stdout, stderr := awa(t, root, "run", "explain", "--last")
	if code != 0 || !strings.Contains(stdout, "recorded omission: effect observation skipped for this recording (record-only, effect-only): build/gen") {
		t.Fatalf("explain --last exit = %d\n%s\n%s", code, stdout, stderr)
	}
	if strings.HasPrefix(stdout, "cache:  hit") {
		t.Fatalf("a reduced record was explained as a hit:\n%s", stdout)
	}
	code, stdout, stderr = awa(t, root, "run", "ls", "--near")
	if code != 0 || !strings.Contains(stdout, "not-reusable(record-only)") || !strings.Contains(stdout, "    recorded omission: effect observation skipped for this recording (record-only, effect-only): build/gen") {
		t.Fatalf("run ls --near exit = %d\n%s\n%s", code, stdout, stderr)
	}
	code, stdout, stderr = awa(t, root, "status")
	if code != 0 || !strings.Contains(stdout, "  omitted:   effect observation skipped for this recording (record-only, effect-only): build/gen") {
		t.Fatalf("status exit = %d\n%s\n%s", code, stdout, stderr)
	}
	code, stdout, stderr = awa(t, root, "run", "explain", "--last", "--json")
	var exp struct {
		Data struct {
			Outcome    string `json:"outcome"`
			Reason     string `json:"reason"`
			Candidates []struct {
				Reason                string                                `json:"reason"`
				Score                 struct{ Matched, Different []string } `json:"score"`
				Differences           []json.RawMessage                     `json:"differences"`
				Effect                *json.RawMessage                      `json:"effect"`
				RecordEffectOmissions *omissionDoc                          `json:"record_effect_omissions"`
			} `json:"candidates"`
			Current map[string]json.RawMessage `json:"current"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &exp); code != 0 || err != nil {
		t.Fatalf("explain --json exit = %d err = %v\n%s", code, err, stderr)
	}
	if len(exp.Data.Candidates) == 0 || exp.Data.Candidates[0].RecordEffectOmissions == nil {
		t.Fatalf("the stored candidate lost its historical omission: %s", stdout)
	}
	if c := exp.Data.Candidates[0]; c.Reason != "record-only" || len(c.Score.Matched)+len(c.Score.Different) != 0 || len(c.Differences) != 0 || c.Effect != nil {
		t.Fatalf("the stored candidate is not reason-only: %s", stdout)
	}
	if exp.Data.Reason == "record-only" {
		t.Fatalf("the historical verdict became the current reason: %s", stdout)
	}
	if _, ok := exp.Data.Current["record_effect_omissions"]; ok || exp.Data.Outcome == "hit" {
		t.Fatalf("the current assessment carried the historical omission or hit: %s", stdout)
	}

	// A clean ordinary run's inline diagnosis names the recording as its nearest
	// previous run, with the same disclosure.
	code, _, stderr = awa(t, root, "run", "--stdin", "null", "--", h, "-out", "built")
	if code != 0 || !strings.Contains(stderr, "nearest previous:") ||
		!strings.Contains(stderr, "  recorded omission: effect observation skipped for this recording (record-only, effect-only): build/gen") {
		t.Fatalf("ordinary run exit = %d, stderr = %q", code, stderr)
	}
}
