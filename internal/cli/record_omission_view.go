package cli

import (
	"fmt"
	"strings"

	"awarer/internal/domain/runcache"
)

// recordEffectOmissionsDoc discloses a recording's effect-only omissions under their
// own meaning: never as validation directories, input exclusions, or effect
// completeness. Dirs is the full recorded set; human summaries are bounded.
type recordEffectOmissionsDoc struct {
	Recording string   `json:"recording"`
	Scope     string   `json:"scope"`
	Dirs      []string `json:"dirs"`
}

func recordEffectOmissionsView(o runcache.RecordEffectOmissions) *recordEffectOmissionsDoc {
	if o.Empty() {
		return nil
	}
	return &recordEffectOmissionsDoc{
		Recording: runcache.RecordEffectOmissionMode,
		Scope:     runcache.RecordEffectOmissionScope,
		Dirs:      append([]string{}, o.Dirs...),
	}
}

const maxRecordOmissionDirsShown = 3

// recordOmissionLine is the one bounded human wording, shared by the run footer, run
// show, and every surface showing a stored recording as a candidate (explain, run ls
// --near, status, the inline diagnosis). It claims no observation, equality or absence for the omitted
// directories and keeps the input scope explicitly out of the omission.
func recordOmissionLine(dirs []string) string {
	shown := make([]string, 0, maxRecordOmissionDirsShown)
	for _, d := range dirs[:min(len(dirs), maxRecordOmissionDirsShown)] {
		// A valid directory name may hold control or bidi characters; render them as the
		// same visible escapes a command line gets. Stored and JSON values stay exact.
		shown = append(shown, commandText([]string{d}))
	}
	label := strings.Join(shown, ", ")
	if extra := len(dirs) - maxRecordOmissionDirsShown; extra > 0 {
		label += fmt.Sprintf(" (+%d more)", extra)
	}
	return fmt.Sprintf("effect observation skipped for this recording (record-only, effect-only): %s; input scope unchanged", label)
}
