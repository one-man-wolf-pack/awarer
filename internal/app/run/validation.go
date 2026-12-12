package run

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"

	"awarer/internal/domain/config"
	"awarer/internal/domain/runcache"
)

// ConflictSource decides the CLI exit class of a refused invocation.
type ConflictSource int

const (
	ConflictCLI ConflictSource = iota + 1
	ConflictConfig
	// ConflictRecorded is a stored run's recorded scope reconstructed for a current
	// assessment; it is neither a new request nor damage to the record.
	ConflictRecorded
)

type ValidationConflictError struct {
	Source  ConflictSource
	Policy  string
	Dir     string
	Origin  string
	Operand string
}

func (e *ValidationConflictError) Error() string {
	return fmt.Sprintf("validation policy %q leaves %q unobserved, but %s %q asks to observe it: an input at or below a waived directory cannot be keyed; narrow the scope or change the policy's unobserved_dirs",
		e.Policy, e.Dir, e.Origin, e.Operand)
}

// CLI operands are checked before configured defaults so their conflict is the one
// reported. A strict ancestor, including ".", is a broader scope the policy refines,
// not a conflict.
func selectValidation(req Request) (*runcache.ValidationScope, error) {
	pol, ok := req.Config.Run.SelectValidation(req.Argv, req.CWD.String())
	if !ok {
		return nil, nil
	}
	probes := make([]runcache.ProbeDefinition, len(pol.IdentityProbes))
	for i, pr := range pol.IdentityProbes {
		probes[i] = runcache.ProbeDefinition{Label: pr.Name, Argv: pr.Argv}
	}
	v, err := runcache.NewValidationScope(pol.Name, pol.UnobservedDirs, probes)
	if err != nil {
		return nil, err
	}
	check := func(src ConflictSource, origin string, operands []string) error {
		for _, op := range operands {
			clean := path.Clean(filepath.ToSlash(op))
			for _, dir := range v.UnobservedDirs {
				if config.PathWithin(clean, dir) {
					return &ValidationConflictError{Source: src, Policy: pol.Name, Dir: dir, Origin: origin, Operand: op}
				}
			}
		}
		return nil
	}
	if req.EffectiveScope != nil {
		if err := check(ConflictRecorded, "the recorded include scope", req.EffectiveScope.Include); err != nil {
			return nil, err
		}
		return &v, nil
	}
	if err := check(ConflictCLI, "--scope", req.Scope.ScopeReplace); err != nil {
		return nil, err
	}
	if err := check(ConflictCLI, "--include", req.Scope.Include); err != nil {
		return nil, err
	}
	if req.Scope.ScopeReplace == nil {
		if err := check(ConflictConfig, "run.default_scope", req.Config.Run.DefaultScope); err != nil {
			return nil, err
		}
	}
	return &v, nil
}

func waivedDirs(v *runcache.ValidationScope) []string {
	if v == nil {
		return nil
	}
	return v.UnobservedDirs
}

// ErrRecordOmissionWithoutRecord refuses effect omissions on any invocation that is
// not an explicit recording: only --record can narrow effect observation, because only
// it guarantees the reduced observation never reads or publishes a reusable entry.
var ErrRecordOmissionWithoutRecord = errors.New("record-only effect omissions require an explicit --record execution")

// recordOmissions resolves the invocation's recording-only effect omissions once.
// They never join the validation scope: the caller composes them with the validation
// waivers only at the effect boundary.
func recordOmissions(req Request) (runcache.RecordEffectOmissions, error) {
	if len(req.RecordEffectOmissions) == 0 {
		return runcache.RecordEffectOmissions{}, nil
	}
	if !req.Policy.Record {
		return runcache.RecordEffectOmissions{}, ErrRecordOmissionWithoutRecord
	}
	return runcache.NewRecordEffectOmissions(req.RecordEffectOmissions)
}

// unionDirs is the sorted, duplicate-free union of two directory lists, nil when both
// are empty so an ordinary run passes the effect observer exactly what it did before.
func unionDirs(a, b []string) []string {
	if len(b) == 0 {
		return a
	}
	out := append(slices.Clone(a), b...)
	slices.Sort(out)
	return slices.Compact(out)
}
