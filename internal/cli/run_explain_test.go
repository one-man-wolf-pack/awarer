package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	apprun "awarer/internal/app/run"
	domainconfig "awarer/internal/domain/config"
	"awarer/internal/domain/runcache"
	"awarer/internal/output"
)

// TestExplainViewSkippedSamplesIncludeReason guards the JSON contract: a skipped
// input sample carries both its path and the reason it was skipped, so an agent
// reasoning about cacheability sees why an input dropped out, not just which one.
func TestExplainViewSkippedSamplesIncludeReason(t *testing.T) {
	res := apprun.ExplainResult{
		Outcome: apprun.OutcomeUncached,
		Reason:  "skipped-inputs",
		Subject: apprun.ExplainSubject{
			Skipped: runcache.SkippedSummary{
				Count:   1,
				Allowed: false,
				Samples: []runcache.SkippedSample{{Path: "big.bin", Reason: "large-file-skip"}},
			},
		},
	}

	data, err := json.Marshal(explainView(res, domainconfig.LayerDefault))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var doc struct {
		Current struct {
			Skipped struct {
				Count   int  `json:"count"`
				Allowed bool `json:"allowed"`
				Samples []struct {
					Path   string `json:"path"`
					Reason string `json:"reason"`
				} `json:"samples"`
			} `json:"skipped"`
		} `json:"current"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, data)
	}
	if doc.Current.Skipped.Count != 1 || len(doc.Current.Skipped.Samples) != 1 {
		t.Fatalf("skipped = %+v, want one sample", doc.Current.Skipped)
	}
	s := doc.Current.Skipped.Samples[0]
	if s.Path != "big.bin" || s.Reason != "large-file-skip" {
		t.Errorf("sample = %+v, want path big.bin / reason large-file-skip", s)
	}
}

// envDifference builds one per-variable environment difference for the rendering tests.
func envDifference(name string) runcache.Difference {
	return runcache.Difference{
		Code:      runcache.DiffEnvChanged,
		Field:     "env",
		Old:       "<absent>",
		New:       "<set:blake3:deadbeef>",
		EnvName:   name,
		EnvChange: runcache.EnvAdded,
	}
}

// TestDifferenceLinesLeadWithThePrimaryReason pins the ordering rule. The comparison
// records differences in field order, which is not the order of usefulness: a reader
// looking at a miss needs the change that decided it before the detail that merely
// accompanies it.
func TestDifferenceLinesLeadWithThePrimaryReason(t *testing.T) {
	cmp := runcache.KeyComparison{Differences: []runcache.Difference{
		envDifference("LANG"),
		{Code: runcache.DiffInputTreeChanged, Field: "input_tree_hash", Old: "blake3:aa", New: "blake3:bb"},
		{Code: runcache.DiffCWDChanged, Field: "cwd", Old: ".", New: "sub"},
	}}
	// cwd outranks env, which outranks the input tree.
	if got := cmp.PrimaryReason(); got != runcache.DiffCWDChanged {
		t.Fatalf("fixture primary reason = %q, want cwd-changed; the ordering assertion below would prove nothing", got)
	}

	lines := differenceLines(cmp)
	if len(lines) != 3 {
		t.Fatalf("lines = %v, want three", lines)
	}
	if !strings.Contains(lines[0], "cwd") {
		t.Errorf("first line = %q, want the primary reason (cwd) to lead", lines[0])
	}
}

// The presentation guard: comparing against evidence recorded under a different
// effective environment can differ in the whole locale family plus the injected
// marker at once. Human output shows a bounded, deterministic prefix and says how
// much it withheld; it never silently truncates, and it never drops a
// non-environment difference to make room.
func TestDifferenceLinesBoundEnvironmentDetail(t *testing.T) {
	diffs := []runcache.Difference{
		{Code: runcache.DiffInputTreeChanged, Field: "input_tree_hash", Old: "blake3:aa", New: "blake3:bb"},
	}
	names := []string{"AWA_RUN", "LANG", "LANGUAGE", "LC_ALL", "LC_COLLATE", "LC_CTYPE", "LC_MESSAGES", "LC_MONETARY", "LC_NUMERIC", "LC_TIME"}
	for _, n := range names {
		diffs = append(diffs, envDifference(n))
	}
	lines := differenceLines(runcache.KeyComparison{Differences: diffs})

	var envLines int
	for _, l := range lines {
		if strings.HasPrefix(l, "env ") {
			envLines++
		}
	}
	if envLines != maxHumanEnvDifferences {
		t.Errorf("printed %d env lines, want the bound %d", envLines, maxHumanEnvDifferences)
	}
	// The prefix is deterministic: the shown names are the first in the comparison's
	// own order, not an arbitrary subset.
	var shownNames []string
	for _, l := range lines {
		if strings.HasPrefix(l, "env ") {
			shownNames = append(shownNames, strings.Fields(l)[1])
		}
	}
	if want := names[:maxHumanEnvDifferences]; !slices.Equal(shownNames, want) {
		t.Errorf("shown env names = %v, want the leading prefix %v", shownNames, want)
	}
	// The non-environment difference survives the bound.
	var sawTree bool
	for _, l := range lines {
		if strings.Contains(l, "input tree changed") {
			sawTree = true
		}
	}
	if !sawTree {
		t.Error("the input-tree difference was dropped; the bound applies to environment detail only")
	}
	// And the omission is stated with exact counts, never implied — directly after the
	// environment lines it counts, so an unrelated difference cannot come between them.
	var noticeAt = -1
	for i, l := range lines {
		if strings.HasPrefix(l, "env: showing") {
			noticeAt = i
		}
	}
	if noticeAt < 0 {
		t.Fatalf("no omission notice in %v", lines)
	}
	if !strings.HasPrefix(lines[noticeAt-1], "env ") {
		t.Errorf("the line before the notice is %q, want the last shown environment difference", lines[noticeAt-1])
	}
	omitted := len(names) - maxHumanEnvDifferences
	for _, want := range []string{
		fmt.Sprintf("showing %d of %d", maxHumanEnvDifferences, len(names)),
		fmt.Sprintf("(+%d more)", omitted),
		"--json",
	} {
		if !strings.Contains(lines[noticeAt], want) {
			t.Errorf("omission line = %q, want it to contain %q", lines[noticeAt], want)
		}
	}
}

// TestDifferenceLinesSayNothingWhenNothingIsOmitted keeps the bound invisible in the
// ordinary case: a run that differs in one variable must not gain a counting line.
func TestDifferenceLinesSayNothingWhenNothingIsOmitted(t *testing.T) {
	lines := differenceLines(runcache.KeyComparison{Differences: []runcache.Difference{envDifference("CI")}})
	if len(lines) != 1 {
		t.Fatalf("lines = %v, want exactly the one difference", lines)
	}
	if strings.Contains(lines[0], "more") {
		t.Errorf("line = %q, want no omission notice when nothing was omitted", lines[0])
	}
}

// TestExplainJSONKeepsEveryDifference proves the bound is presentation only. An agent
// diagnosing a miss must still receive the complete typed difference set, and the
// comparison that decides cacheability is untouched by how it is displayed.
func TestExplainJSONKeepsEveryDifference(t *testing.T) {
	diffs := []runcache.Difference{}
	names := []string{"AWA_RUN", "LANG", "LANGUAGE", "LC_ALL", "LC_COLLATE", "LC_CTYPE", "LC_MESSAGES", "LC_MONETARY", "LC_NUMERIC", "LC_TIME"}
	for _, n := range names {
		diffs = append(diffs, envDifference(n))
	}
	cmp := runcache.KeyComparison{Differences: diffs}

	if got := len(differenceLines(cmp)); got >= len(names) {
		t.Fatalf("human output printed %d lines for %d differences; it is not bounded", got, len(names))
	}
	view := explainView(apprun.ExplainResult{Outcome: apprun.OutcomeMiss, Differences: cmp}, domainconfig.LayerDefault)
	if got := len(view.Differences); got != len(names) {
		t.Errorf("JSON differences = %d, want all %d: truncation must not reach the machine surface", got, len(names))
	}
}

func TestExplainExactMatchProjectsUnknownFactsAsNull(t *testing.T) {
	id, err := runcache.NewRunID(1, strings.NewReader(strings.Repeat("x", 16)))
	if err != nil {
		t.Fatal(err)
	}
	hit := func(healthy bool) *apprun.ExactHit { return &apprun.ExactHit{RunID: id, Healthy: healthy} }
	cases := []struct {
		name  string
		exact apprun.ExactMatch
		json  string
		human string
	}{
		{"absent", apprun.ExactMatch{Assessment: apprun.ExactComplete},
			`{"assessment":"complete","exists":false,"run_id":"","healthy":false}`, ""},
		{"healthy", apprun.ExactMatch{Assessment: apprun.ExactComplete, Hit: hit(true)},
			`{"assessment":"complete","exists":true,"run_id":"` + id.String() + `","healthy":true}`, "exact match: " + id.Short() + " (healthy)"},
		{"unhealthy", apprun.ExactMatch{Assessment: apprun.ExactComplete, Hit: hit(false)},
			`{"assessment":"complete","exists":true,"run_id":"` + id.String() + `","healthy":false}`, "exact match: " + id.Short() + " (unhealthy)"},
		{"lookup unavailable", apprun.ExactMatch{Assessment: apprun.ExactLookupUnavailable},
			`{"assessment":"lookup-unavailable","exists":null,"run_id":"","healthy":null}`, "exact match: unavailable"},
		{"health unavailable", apprun.ExactMatch{Assessment: apprun.ExactHealthUnavailable, Hit: hit(false)},
			`{"assessment":"health-unavailable","exists":true,"run_id":"` + id.String() + `","healthy":null}`, "exact match: " + id.Short() + " (health unavailable)"},
		{"never established", apprun.ExactMatch{},
			`{"assessment":"lookup-unavailable","exists":null,"run_id":"","healthy":null}`, "exact match: unavailable"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := apprun.ExplainResult{Outcome: apprun.OutcomeDisabled, Reason: "no-cache", Subject: apprun.ExplainSubject{Exact: c.exact}}
			data, err := json.Marshal(explainView(res, domainconfig.LayerDefault))
			if err != nil {
				t.Fatal(err)
			}
			var doc struct {
				ExactMatch json.RawMessage `json:"exact_match"`
			}
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}
			if string(doc.ExactMatch) != c.json {
				t.Errorf("exact_match = %s, want %s", doc.ExactMatch, c.json)
			}

			var stdout, stderr bytes.Buffer
			renderExplain(output.New(&stdout, &stderr), res, domainconfig.LayerDefault, true, domainconfig.TimeRelative, time.Unix(0, 0))
			var got string
			for line := range strings.Lines(stdout.String()) {
				if strings.HasPrefix(line, "exact match:") {
					got = strings.TrimSpace(line)
				}
			}
			if got != c.human {
				t.Errorf("human exact line = %q, want %q", got, c.human)
			}
		})
	}
}

// TestRenderExplainSkippedAndStdin renders explain's known skipped-input facts and
// the source of its stdin model for both unkeyed-stdin tokens, keeping each token.
func TestRenderExplainSkippedAndStdin(t *testing.T) {
	render := func(res apprun.ExplainResult, observed bool) string {
		var stdout, stderr bytes.Buffer
		renderExplain(output.New(&stdout, &stderr), res, domainconfig.LayerDefault, observed, domainconfig.TimeRelative, time.Unix(0, 0))
		return stdout.String()
	}

	skipped := apprun.ExplainResult{Outcome: apprun.OutcomeUncached, Reason: "skipped-inputs", Subject: apprun.ExplainSubject{
		Skipped: runcache.SkippedSummary{Count: 5, Samples: []runcache.SkippedSample{{Path: "locked.db", Reason: "permission-denied"}}},
	}}
	out := render(skipped, true)
	for _, want := range []string{"reason: skipped inputs\n", "skipped: 5 input(s) not read\n", "    locked.db (permission-denied) (+4 more)\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("skipped explain missing %q:\n%s", want, out)
		}
	}
	skipped.Subject.Skipped.Allowed = true
	skipped.Outcome, skipped.Reason = apprun.OutcomeMiss, ""
	if out := render(skipped, true); !strings.Contains(out, "skipped: 5 input(s) not read; skipping permitted by --allow-skipped-inputs\n") ||
		strings.Contains(out, "reusable") {
		t.Errorf("allowed skip explain:\n%s", out)
	}

	tty := apprun.ExplainResult{Outcome: apprun.OutcomeUncached, Reason: "tty-not-keyed",
		Subject: apprun.ExplainSubject{KeyInput: runcache.KeyInput{StdinMode: runcache.StdinTTY}}}
	out = render(tty, true)
	if !strings.Contains(out, "reason: tty not keyed\n") ||
		!strings.Contains(out, "stdin:  was an inherited character device under --allow-tty (a terminal, or a device such as /dev/null)") ||
		!strings.Contains(out, "(observed on this explain's own stdin; a later awa run observes its own)") {
		t.Errorf("tty explain:\n%s", out)
	}
	pipe := apprun.ExplainResult{Outcome: apprun.OutcomeUncached, Reason: "stdin-not-keyed",
		Subject: apprun.ExplainSubject{KeyInput: runcache.KeyInput{StdinMode: runcache.StdinPipe}}}
	if out := render(pipe, false); !strings.Contains(out, "stdin:  was piped or redirected") ||
		!strings.Contains(out, "(restored from the stored run)") {
		t.Errorf("stored pipe explain:\n%s", out)
	}
	if out := render(apprun.ExplainResult{Outcome: apprun.OutcomeMiss}, true); strings.Contains(out, "stdin:") || strings.Contains(out, "skipped:") {
		t.Errorf("plain miss renders stdin/skipped lines:\n%s", out)
	}
}
