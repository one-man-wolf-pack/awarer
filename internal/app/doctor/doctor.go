// Package doctor implements the "awa doctor" use case: it inspects a project's
// durable .awa state through the same repositories the rest of awa reads it
// through, records what it finds as typed domain findings, and — only when asked —
// performs a small, closed set of mechanically-safe repairs.
//
// The governing rule is that doctor never turns unknown damage into "healthy"
// state. Every check reuses an existing read/validation boundary (the checkpoint,
// run, blob, and index repositories), so a corrupt record is surfaced exactly as
// those stores already classify it rather than re-parsed by a more forgiving
// reader. Repairs are limited to removing orphan temp artifacts, provably-stale
// recognized locks, the derived worktree index, and the recognized files of a
// checkpoint publication that has no header, plus restoring the awa-owned
// .awa/.gitignore guard; doctor never deletes a committed checkpoint, run, or blob.
package doctor

import (
	"context"
	"os"
	"time"

	"awarer/internal/app/lockrelease"
	domconfig "awarer/internal/domain/config"
	"awarer/internal/domain/doctor"
	"awarer/internal/domain/paths"
	"awarer/internal/infra/checkpointjson"
	"awarer/internal/infra/fsx"
	"awarer/internal/infra/gitmeta"
	"awarer/internal/infra/lockfile"
	"awarer/internal/infra/projfs"
)

// GitTracker reports whether .awa is tracked by git. It is the one external seam
// doctor injects (gitmeta.Provider satisfies it) so the git checker is testable
// without a real repository; every other subsystem is exercised with real
// filesystem fixtures.
type GitTracker interface {
	AwaTracking(ctx context.Context) (gitmeta.Tracking, error)
}

// Deps carries the ambient, injectable inputs doctor needs that are not derived
// from the project itself: a clock, the local hostname and a process-liveness
// probe (for stale-lock classification), the stale-lock threshold, and an optional
// GitTracker override. Zero-valued fields fall back to real-environment defaults,
// so production wiring can pass an empty Deps.
type Deps struct {
	Now          func() time.Time
	Hostname     string
	ProcessAlive func(pid int) bool
	StaleAfter   time.Duration
	// Git overrides the git tracker. When nil, Run builds gitmeta.New(root).
	Git GitTracker
	// Locks acquires exclusive access for the --repair pass: the destructive repairs
	// (removing leftovers, rebuilding the index) must not race a concurrent writer or
	// collector. It is optional: a nil acquirer skips locking, and read-only diagnosis
	// never locks.
	Locks LockAcquirer
	// Sizing bounds the store capacity advisory's walk; a zero field takes the
	// production default (defaultSizingMaxEntries, defaultSizingMaxDepth).
	Sizing fsx.TreeLimits
	// Watched bounds the explicit watched-root audit; a zero field takes its
	// production default.
	Watched WatchedLimits
}

// LockAcquirer takes the exclusive collector lock for doctor's repair pass and waits
// out any in-flight writer, so the repairs run with the store to themselves. Acquire
// returns a release function the caller defers, or a lock-timeout error if exclusive
// access is not reached in time. The lockfile-backed adapter wired at the composition
// root satisfies it.
type LockAcquirer interface {
	Acquire() (release func() error, err error)
}

// Request is one doctor invocation against an already-resolved, config-loaded
// project. Strict raises verification depth; Repair opts into the safe repairs;
// Capacity opts into the watched-root capacity audit, which authorizes no repair.
type Request struct {
	Project projfs.Project
	// Resolved is the composed config plus provenance, so a config finding can name
	// the exact layer (shared awa.toml, local .awa/config.toml, or --config) a value
	// came from instead of assuming the local path.
	Resolved domconfig.ResolvedConfig
	Strict   bool
	Repair   bool
	Capacity bool
}

// Service runs the doctor checks. It is constructed with Deps and is safe to reuse
// across requests; it holds no per-request state.
type Service struct {
	now          func() time.Time
	hostname     string
	processAlive func(pid int) bool
	staleAfter   time.Duration
	git          GitTracker
	locks        LockAcquirer
	sizing       fsx.TreeLimits
	sizeTree     sizeTreeFunc
	watched      WatchedLimits
	listWatched  listDirFunc
	// permissions is the platform's permission-check method; tests substitute the
	// other platform's to cover both projections on one host.
	permissions doctor.PermissionCheck
	// removeRemnant removes one incomplete checkpoint publication; tests act between
	// removals through it.
	removeRemnant func(context.Context, paths.Layout, doctor.RepairAction) (checkpointjson.Remnant, error)
}

// New builds a Service, filling in real-environment defaults for any zero-valued
// dependency. The git tracker is left nil here and resolved per-request from the
// project root unless Deps.Git was supplied.
func New(d Deps) *Service {
	s := &Service{
		now:           d.Now,
		hostname:      d.Hostname,
		processAlive:  d.ProcessAlive,
		staleAfter:    d.StaleAfter,
		git:           d.Git,
		locks:         d.Locks,
		sizing:        d.Sizing,
		sizeTree:      fsx.SizeTreeWithin,
		watched:       d.Watched.withDefaults(),
		listWatched:   eachScanDirEntry,
		permissions:   platformPermissionCheck,
		removeRemnant: removeRemnant,
	}
	if s.sizing.MaxEntries <= 0 {
		s.sizing.MaxEntries = defaultSizingMaxEntries
	}
	if s.sizing.MaxDepth <= 0 {
		s.sizing.MaxDepth = defaultSizingMaxDepth
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.hostname == "" {
		if h, err := os.Hostname(); err == nil {
			s.hostname = h
		}
	}
	if s.processAlive == nil {
		s.processAlive = lockfile.ProcessAlive
	}
	if s.staleAfter <= 0 {
		s.staleAfter = lockfile.DefaultStaleAfter
	}
	return s
}

// Run performs every subsystem check and, when Request.Repair is set, executes the
// safe repairs derived from the repairable findings. It returns a DoctorResult
// whose health and summary are derived from the findings. It returns a non-nil
// error only for a failure that prevents diagnosis or the repair pass (for example
// the project layout cannot be resolved, or an interruption); ordinary corruption is
// reported as findings, never as an error, so a damaged project still produces a full
// report. A repair pass stopped part-way, or whose lock release failed, returns the
// report of the repairs it completed with the error; that report is not a complete
// diagnosis.
func (s *Service) Run(ctx context.Context, req Request) (_ doctor.DoctorResult, err error) {
	layout, err := req.Project.Paths()
	if err != nil {
		return doctor.DoctorResult{}, err
	}

	rep := &report{}
	s.checkLayout(layout, rep)
	s.checkCheckpoints(ctx, layout, req.Strict, rep)
	s.checkRuns(ctx, layout, rep)
	s.checkRestores(ctx, layout, rep)
	// The three checks above walk local history and stop early on cancellation; surface
	// a Ctrl+C as an interruption rather than returning a silently partial diagnosis.
	if err := ctx.Err(); err != nil {
		return doctor.DoctorResult{}, err
	}
	s.checkIndex(layout, req.Strict, rep)
	s.checkTemp(layout, rep)
	s.checkLocks(layout, rep)
	s.checkGit(ctx, layout, rep)
	s.checkStateGitignore(layout, rep)
	// Local-privacy diagnostics: config posture, private permissions, and ambiguous
	// project roots.
	s.checkConfig(ctx, layout, req.Resolved, rep)
	s.checkPermissions(layout, rep)
	s.checkMarkers(layout, rep)
	// The store capacity advisory runs last and on its own budget, so sizing that is
	// disabled, fails, or stops early cannot curtail the integrity checks above.
	capacity, err := s.measureStore(ctx, layout, req.Resolved.Config().Doctor.StoreWarningSize, rep)
	if err != nil {
		return doctor.DoctorResult{}, err
	}
	// The watched-root audit is opt-in: without --capacity doctor neither searches nor
	// sizes project output. It runs after the integrity checks for the same reason the
	// store sizing does, and like it is read-only.
	var watched doctor.WatchedRootAudit
	if req.Capacity {
		watched, err = s.auditWatched(ctx, layout.Root(), req.Resolved.Config(), rep)
		if err != nil {
			return doctor.DoctorResult{}, err
		}
	}
	// The capture-eligibility check and the sizing walks run under ctx; a cancellation
	// there is an interruption, never an incomplete-check finding or a partial size.
	if err := ctx.Err(); err != nil {
		return doctor.DoctorResult{}, err
	}

	if req.Repair {
		// The repairs are destructive (removing orphan temp, stale locks and headerless
		// checkpoint remnants, rebuilding the derived index), so take exclusive access first: the collector lock excludes
		// gc, and the acquirer waits out any writer already in flight while new writers
		// stand down for the lock. A failure to reach exclusive access in time is a
		// lock-timeout error, distinct from corruption. Diagnosis above is read-only and
		// unlocked. A failed release is reported with the completed repairs, which
		// stand.
		// Holding the collector lock also settles a stale file-token gc.lock: taking the
		// lock reclaimed it, so the repair pass records that rather than unlinking a path.
		collectorHeld := false
		if s.locks != nil {
			release, lerr := s.locks.Acquire()
			if lerr != nil {
				return doctor.DoctorResult{}, lerr
			}
			defer func() { err = lockrelease.Join(err, release()) }()
			collectorHeld = true
		}
		// A pass that stops early — a cancellation — has still made the repairs before
		// it; the report of those is returned with the error, never as a clean finish.
		if err := s.repair(ctx, layout, rep, collectorHeld); err != nil {
			return s.result(rep, capacity, watched), err
		}
	}

	return s.result(rep, capacity, watched), nil
}

func (s *Service) result(rep *report, capacity doctor.StoreCapacity, watched doctor.WatchedRootAudit) doctor.DoctorResult {
	return doctor.NewResult(rep.passed, rep.findings).WithStoreCapacity(capacity).WithWatchedRoots(watched).
		WithPermissionCheck(s.permissions)
}

// report accumulates the outcome of the subsystem checks: a count of checks that
// passed with nothing to say, and the findings recorded. Checkers append to it;
// repair mutates findings in place to mark them repaired.
type report struct {
	passed   int
	findings []doctor.Finding
}

func (r *report) pass() { r.passed++ }

func (r *report) add(f doctor.Finding) { r.findings = append(r.findings, f) }

// finding builds a validated finding or panics. Every argument is a compile-time
// constant the checkers control, so a construction failure is a programmer error,
// not a runtime condition — failing loud here keeps an invalid finding out of every
// report.
//
// It also enforces the one direction of the repairability contract that has a
// dangerous failure mode: repairable=true requires a repair kind for the code.
// Claiming it without one puts a finding in the report that `--repair` can never
// clear, and since an unrepaired repairable finding is exit 5, `awa doctor --repair`
// would then fail forever on a project nothing is actually wrong with.
//
// The reverse is deliberately NOT enforced. repairKindFor names an available repair
// mechanism; observed state decides whether applying it to this finding is safe, so
// repairable is a property of the individual finding rather than of its code, and both
// values stay legal for the same code.
func finding(code doctor.FindingCode, sev doctor.Severity, sub doctor.Subsystem, path, subject, message string, repairable bool) doctor.Finding {
	if repairable {
		if _, ok := repairKindFor(code); !ok {
			panic("doctor: finding " + code.String() + " is marked repairable but has no repair kind; " +
				"--repair could never clear it and doctor would stay at exit 5")
		}
	}
	f, err := doctor.NewFinding(code, sev, sub, path, subject, message, repairable)
	if err != nil {
		panic("doctor: invalid finding construction: " + err.Error())
	}
	return f
}
