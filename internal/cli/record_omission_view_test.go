package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"awarer/internal/domain/runcache"
)

func TestRecordOmissionHumanLineEscapesAndJSONStaysExact(t *testing.T) {
	hostile := "build/\x1b[31mred\u202egen"
	om, err := runcache.NewRecordEffectOmissions([]string{hostile, "a", "b", "c"})
	if err != nil {
		t.Fatalf("the fixture must be a valid omission: %v", err)
	}

	line := recordOmissionLine(om.Dirs)
	if strings.ContainsAny(line, "\x1b\u202e") {
		t.Fatalf("raw control or bidi characters reached the human line: %q", line)
	}
	if !strings.Contains(line, `build/\x1b[31mred\u202egen`) {
		t.Fatalf("the escaped path is not visible: %q", line)
	}
	if !strings.Contains(line, ": a, b, build/") || !strings.Contains(line, "(+1 more); input scope unchanged") {
		t.Fatalf("the bounded list changed: %q", line)
	}
	if plain := recordOmissionLine([]string{"build/gen"}); !strings.Contains(plain, ": build/gen; input scope unchanged") {
		t.Fatalf("ordinary text changed: %q", plain)
	}

	data, err := json.Marshal(recordEffectOmissionsView(om))
	if err != nil {
		t.Fatal(err)
	}
	var doc recordEffectOmissionsDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(doc.Dirs, om.Dirs) || !slices.Contains(doc.Dirs, hostile) {
		t.Fatalf("JSON dirs = %q, want the exact recorded values", doc.Dirs)
	}
}
