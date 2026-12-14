package acceptance

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The generation-2 run store the published v0.4.1 release wrote; see
// testdata/predecessor-v2/PROVENANCE.md. No older binary runs here.
const (
	v2Fixture     = "testdata/predecessor-v2"
	v2ReusableRun = "18f120a8e2e55b18fd32b88503e46e2c"
	v2MutatingRun = "18f120a8e81577305531befa335c22ca"
)

// verifyV2FixtureBytes checks the retained files against the SHA256SUMS written when
// they were captured, and that nothing was added beside them.
func verifyV2FixtureBytes(t *testing.T) {
	t.Helper()
	f, err := os.Open(filepath.Join(v2Fixture, "SHA256SUMS"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var listed []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		sum, name, ok := strings.Cut(sc.Text(), "  ")
		if !ok {
			t.Fatalf("malformed SHA256SUMS line %q", sc.Text())
		}
		data, err := os.ReadFile(filepath.Join(v2Fixture, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		if got := sha256.Sum256(data); hex.EncodeToString(got[:]) != sum {
			t.Errorf("%s no longer holds the bytes v0.4.1 wrote", name)
		}
		listed = append(listed, name)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	var present []string
	err = filepath.WalkDir(filepath.Join(v2Fixture, "records"), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(v2Fixture, p)
		present = append(present, filepath.ToSlash(rel))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(listed)
	slices.Sort(present)
	if !slices.Equal(listed, present) {
		t.Fatalf("fixture files = %v, SHA256SUMS lists %v", present, listed)
	}
}

func predecessorV2Project(t *testing.T) string {
	t.Helper()
	verifyV2FixtureBytes(t)
	root := initProject(t)
	copyTree(t, filepath.Join(v2Fixture, "records"), filepath.Join(root, ".awa"))
	return root
}

func decodeData(t *testing.T, stdout, command string, data any) {
	t.Helper()
	if err := json.Unmarshal(assertEnvelope(t, stdout, command), data); err != nil {
		t.Fatalf("%s data: %v", command, err)
	}
}

func TestPredecessorV2RunEvidenceReadsAndKeepsHistoricalReuse(t *testing.T) {
	root := predecessorV2Project(t)

	code, stdout, stderr := awa(t, root, "run", "log", "--json")
	if code != 0 {
		t.Fatalf("run log exit = %d stderr = %q", code, stderr)
	}
	var log []struct {
		ID          string `json:"id"`
		Reuse       string `json:"reuse"`
		ReuseReason string `json:"reuse_reason"`
		Mutation    string `json:"mutation"`
		Healthy     bool   `json:"healthy"`
	}
	decodeData(t, stdout, "run.log", &log)
	got := map[string]string{}
	for _, e := range log {
		if !e.Healthy {
			t.Errorf("run %s reads as unhealthy", e.ID)
		}
		got[e.ID] = e.Reuse + "/" + e.ReuseReason + "/" + e.Mutation
	}
	if want := map[string]string{
		v2ReusableRun: "reusable//unchanged",
		v2MutatingRun: "non-reusable/mutated-state/changed",
	}; len(got) != len(want) || got[v2ReusableRun] != want[v2ReusableRun] || got[v2MutatingRun] != want[v2MutatingRun] {
		t.Errorf("recorded history = %v, want %v", got, want)
	}

	code, stdout, stderr = awa(t, root, "run", "show", v2ReusableRun, "--json")
	var show struct {
		Run struct {
			Command []string `json:"command"`
		} `json:"run"`
		Execution struct {
			Exit struct {
				Kind string `json:"kind"`
				Code int    `json:"code"`
			} `json:"exit"`
		} `json:"execution"`
		Reuse struct {
			State string `json:"state"`
		} `json:"reuse"`
	}
	if code != 0 {
		t.Fatalf("run show exit = %d stderr = %q", code, stderr)
	}
	decodeData(t, stdout, "run.show", &show)
	if show.Reuse.State != "reusable" || show.Execution.Exit.Kind != "normal" || show.Execution.Exit.Code != 0 ||
		!slices.Equal(show.Run.Command, []string{"sh", "-c", `printf "fixture stdout\n"; printf "fixture stderr\n" >&2`}) {
		t.Errorf("run show = %+v", show)
	}
	for stream, want := range map[string]string{"--stdout": "fixture stdout\n", "--stderr": "fixture stderr\n"} {
		if code, out, errOut := awa(t, root, "run", "show", v2ReusableRun, stream); code != 0 || out != want {
			t.Errorf("run show %s exit = %d output = %q stderr = %q, want %q", stream, code, out, errOut, want)
		}
	}

	for _, ref := range []string{"run:" + v2ReusableRun + ":before", "run:" + v2MutatingRun + ":after"} {
		if code, d := resolveJSON(t, root, ref); code != 0 || d.Outcome != "resolved" || d.State == nil || d.State.EvidenceBoundary.PathCoverage != "recorded" {
			t.Errorf("resolve %s exit = %d = %+v, want resolved with the recorded coverage", ref, code, d)
		}
	}
	code, stdout, stderr = awa(t, root, "changes", "run:"+v2MutatingRun+":before..run:"+v2MutatingRun+":after")
	if code != 0 || !strings.Contains(stdout, "A made.txt") || strings.Contains(stdout, "input.txt") || strings.Contains(stdout, ".awaignore") {
		t.Errorf("changes exit = %d stdout = %q stderr = %q, want only the added made.txt", code, stdout, stderr)
	}

	// The run was published reusable under v0.4.1 and its pointer still reads. Re-keyed
	// now, the older binary identity alone differs, so the current decision is a miss.
	code, stdout, stderr = awa(t, root, "run", "explain", "--json", "--from-run", v2ReusableRun, "--to-now")
	var exp struct {
		Outcome    string `json:"outcome"`
		ExactMatch struct {
			Exists *bool `json:"exists"`
		} `json:"exact_match"`
		Differences []struct {
			Code string `json:"code"`
			Old  string `json:"old"`
		} `json:"differences"`
		Candidates []struct {
			RunID   string `json:"run_id"`
			Healthy bool   `json:"healthy"`
		} `json:"candidates"`
	}
	if code != 0 {
		t.Fatalf("explain exit = %d stderr = %q", code, stderr)
	}
	decodeData(t, stdout, "run.explain", &exp)
	if exp.Outcome != "miss" || exp.ExactMatch.Exists == nil || *exp.ExactMatch.Exists {
		t.Errorf("current decision = %q exact exists %v, want a miss with no entry for the current key", exp.Outcome, exp.ExactMatch.Exists)
	}
	if len(exp.Candidates) != 1 || exp.Candidates[0].RunID != v2ReusableRun || !exp.Candidates[0].Healthy {
		t.Errorf("explain candidates = %+v, want the healthy predecessor run", exp.Candidates)
	}
	if !slices.ContainsFunc(exp.Differences, func(d struct {
		Code string `json:"code"`
		Old  string `json:"old"`
	}) bool {
		return d.Code == "awa-version-changed" && d.Old == "v0.4.1"
	}) {
		t.Errorf("explain differences = %+v, want the v0.4.1 identity named", exp.Differences)
	}

	code, stdout, stderr = awa(t, root, "run", "ls", "--all", "--json")
	var ls struct {
		Reusable []struct {
			ID       string `json:"id"`
			Reusable bool   `json:"reusable"`
			Reason   string `json:"reason"`
		} `json:"reusable"`
	}
	if code != 0 {
		t.Fatalf("run ls exit = %d stderr = %q", code, stderr)
	}
	decodeData(t, stdout, "run.ls", &ls)
	listed := map[string]bool{}
	for _, row := range ls.Reusable {
		listed[row.ID] = true
		if row.Reusable || row.Reason == "" {
			t.Errorf("run ls claims current reuse of %s (%q)", row.ID, row.Reason)
		}
	}
	if len(listed) != 2 || !listed[v2ReusableRun] || !listed[v2MutatingRun] {
		t.Errorf("run ls --all rows = %v, want both predecessor runs assessed", listed)
	}

	code, stdout, stderr = awa(t, root, "doctor", "--json")
	if code != 0 {
		t.Fatalf("doctor exit = %d flags readable predecessor runs: %s %s", code, stdout, stderr)
	}
	var doc struct {
		Health   string            `json:"health"`
		Findings []json.RawMessage `json:"findings"`
	}
	decodeData(t, stdout, "doctor", &doc)
	if doc.Health != "ok" || len(doc.Findings) != 0 {
		t.Errorf("doctor health = %q findings = %s, want ok with none", doc.Health, doc.Findings)
	}
}
