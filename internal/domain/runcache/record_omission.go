package runcache

import (
	"fmt"
	"slices"

	"awarer/internal/domain/config"
)

// RecordEffectOmissionMode and RecordEffectOmissionScope name the meaning of a
// RecordEffectOmissions set wherever it is projected: it was chosen for one explicit
// recording, and it narrowed only the project-local effect observation.
const (
	RecordEffectOmissionMode  = "record-only"
	RecordEffectOmissionScope = "effect-only"
)

// RecordEffectOmissions are the exact project-relative directories one explicit
// --record execution left out of effect-root discovery and both effect observations.
// It is not validation authority: it waives no input, asserts nothing about replay,
// and is never key material, so a stored invocation reconstructed for a current
// assessment does not carry it. Its presence on a run makes the record history that
// can never be a replay source (see RunEntry.Validate).
type RecordEffectOmissions struct {
	Dirs []string
}

// NewRecordEffectOmissions validates each directory with the named-validation
// directory rules (clean, confined, non-root, no protected component), then sorts and
// deduplicates the set. An empty input yields the empty set.
func NewRecordEffectOmissions(dirs []string) (RecordEffectOmissions, error) {
	out := RecordEffectOmissions{Dirs: slices.Clone(dirs)}
	slices.Sort(out.Dirs)
	out.Dirs = slices.Compact(out.Dirs)
	if len(out.Dirs) == 0 {
		out.Dirs = nil
	}
	if err := out.Validate(); err != nil {
		return RecordEffectOmissions{}, err
	}
	return out, nil
}

// Empty reports whether no directory was omitted.
func (o RecordEffectOmissions) Empty() bool { return len(o.Dirs) == 0 }

// Validate checks a set read back from storage: every directory well-formed, the list
// sorted and unique.
func (o RecordEffectOmissions) Validate() error {
	for i, d := range o.Dirs {
		if p := config.ValidationDirProblem(d); p != "" {
			return fmt.Errorf("record-only effect omission %d: %s", i, p)
		}
		if i > 0 && o.Dirs[i-1] >= d {
			return fmt.Errorf("record-only effect omissions are not sorted and unique")
		}
	}
	return nil
}

// validateRecordOmissions keeps a reduced effect observation out of reuse: a run
// whose effect walk omitted directories is deliberate record-only history, never a
// cacheable decision or a reusable entry.
func (e RunEntry) validateRecordOmissions() error {
	if e.RecordEffectOmissions.Empty() {
		return nil
	}
	if err := e.RecordEffectOmissions.Validate(); err != nil {
		return err
	}
	if e.Decision.Cacheable || e.Reuse.Kind() != ReuseRecordOnly || e.Reuse.Reason() != ReasonRecordOnly {
		return fmt.Errorf("a run with record-only effect omissions must be record-only history (reason %s), not %s", ReasonRecordOnly, e.Reuse)
	}
	return nil
}
