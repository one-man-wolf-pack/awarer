package configcmd

import (
	"runtime"
	"slices"

	"awarer/internal/domain/config"
	"awarer/internal/domain/runcache"
)

// View is a JSON- and human-friendly projection of a domain config. Enums,
// byte sizes, and durations are rendered as their canonical string forms (e.g.
// "normal", "50MiB", "7d") so the effective output reads like a config file.
type View struct {
	Scope      ScopeView      `json:"scope"`
	History    HistoryView    `json:"history"`
	Hashing    HashingView    `json:"hashing"`
	Checkpoint CheckpointView `json:"checkpoint"`
	Run        RunView        `json:"run"`
	GC         GCView         `json:"gc"`
	Diff       DiffView       `json:"diff"`
	Locks      LocksView      `json:"locks"`
	Doctor     DoctorView     `json:"doctor"`
	UI         UIView         `json:"ui"`
}

// UIView shows human-presentation policy. Time governs human timestamp rendering
// only; JSON always uses machine timestamps.
type UIView struct {
	Time string `json:"time"`
}

// ScopeView shows both the user's additive ExtraExcludes (what a config file
// would carry) and the EffectiveExcludes the history/checkpoint family actually
// scans under — the product baseline/history defaults plus the scope and history
// additions — so the resolved policy is visible without implying the file should
// repeat the defaults.
type ScopeView struct {
	Include                []string `json:"include"`
	ExtraExcludes          []string `json:"extra_excludes"`
	EffectiveExcludes      []string `json:"effective_excludes"`
	UseGitignore           bool     `json:"use_gitignore"`
	UseAwaignore           bool     `json:"use_awaignore"`
	FollowSymlinks         bool     `json:"follow_symlinks"`
	SymlinkMaxDepth        int      `json:"symlink_max_depth"`
	AllowSymlinkRootEscape bool     `json:"allow_symlink_root_escape"`
}

// HistoryView shows the history-only additive excludes, which affect awa checkpoint,
// awa changes, and awa diff but not the run input scan.
type HistoryView struct {
	ExtraExcludes []string `json:"extra_excludes"`
}

type HashingView struct {
	TrustMode       string `json:"trust_mode"`
	MaxFileSize     string `json:"max_file_size"`
	LargeFilePolicy string `json:"large_file_policy"`
}

type CheckpointView struct {
	StoreFileContents bool `json:"store_file_contents"`
	// HashOnlyPatterns is always an array: an explicit empty selection is policy
	// and renders as [], never null.
	HashOnlyPatterns []string `json:"hash_only_patterns"`
	DiffContext      int      `json:"diff_context"`
	RenameDetection  bool     `json:"rename_detection"`
}

type RunView struct {
	DefaultScope []string `json:"default_scope"`
	// ExtraExcludes is the user's additive run-only excludes; EffectiveExcludes
	// is what the run input scan resolves to (baseline plus the common scope and
	// run additions, with the history-only defaults deliberately omitted).
	ExtraExcludes     []string `json:"extra_excludes"`
	EffectiveExcludes []string `json:"effective_excludes"`
	UseGitignore      bool     `json:"use_gitignore"`
	UseAwaignore      bool     `json:"use_awaignore"`
	EnvAllowlist      []string `json:"env_allowlist"`
	// EffectiveEnvAllowlist is the platform effective set of *inherited* env names shown
	// for observability — the names a run reads from the caller, keys, and passes on when
	// present. Computed by runcache.EffectiveEnvNames; the baseline composition lives
	// there. It is names only: no ambient value is ever projected here.
	EffectiveEnvAllowlist []string `json:"effective_env_allowlist"`
	// InjectedEnv is what awa itself states into every executed child, as NAME=VALUE.
	// These are fixed product constants rather than inherited values, so — unlike the
	// inherited names — the value is shown. It is a separate field on purpose:
	// env_allowlist is user configuration, and folding an unconfigurable injected fact
	// into it would tell the user they can change something they cannot.
	InjectedEnv     []string `json:"injected_env"`
	TTL             string   `json:"ttl"`
	MaxStdoutSize   string   `json:"max_stdout_size"`
	MaxStderrSize   string   `json:"max_stderr_size"`
	CaptureOutput   bool     `json:"capture_output"`
	CacheFailedRuns bool     `json:"cache_failed_runs"`
	// ExtraEffectRoots is the user's additive watched generated-output roots;
	// EffectiveEffectRoots is the full watch list (built-in defaults plus the
	// additions) the run cache observes with a bounded stat signature.
	ExtraEffectRoots     []string         `json:"extra_effect_roots"`
	EffectiveEffectRoots []string         `json:"effective_effect_roots"`
	Validation           []ValidationView `json:"validation"`
	// RequiredEnv is the declared command environment requirements: names only. It
	// describes configuration, not a run, so it never reports whether a caller
	// currently has the variables; a selected command's required names join its own
	// inherited set at run time and are not folded into EffectiveEnvAllowlist.
	RequiredEnv []RequiredEnvView `json:"required_env"`
}

type RequiredEnvView struct {
	Argv  []string `json:"argv"`
	CWD   string   `json:"cwd"`
	Names []string `json:"names"`
}

func requiredEnvViews(ds []config.EnvRequirement) []RequiredEnvView {
	out := make([]RequiredEnvView, len(ds))
	for i, d := range ds {
		out[i] = RequiredEnvView{Argv: slices.Clone(d.Argv), CWD: d.CWD, Names: slices.Clone(d.Names)}
	}
	return out
}

type ValidationView struct {
	Name           string              `json:"name"`
	Argv           []string            `json:"argv"`
	CWD            string              `json:"cwd"`
	UnobservedDirs []string            `json:"unobserved_dirs"`
	IdentityProbes []IdentityProbeView `json:"identity_probes"`
}

type IdentityProbeView struct {
	Name string   `json:"name"`
	Argv []string `json:"argv"`
}

func validationViews(ps []config.ValidationPolicy) []ValidationView {
	out := make([]ValidationView, len(ps))
	for i, p := range ps {
		probes := make([]IdentityProbeView, len(p.IdentityProbes))
		for j, pr := range p.IdentityProbes {
			probes[j] = IdentityProbeView{Name: pr.Name, Argv: slices.Clone(pr.Argv)}
		}
		out[i] = ValidationView{Name: p.Name, Argv: slices.Clone(p.Argv), CWD: p.CWD, UnobservedDirs: slices.Clone(p.UnobservedDirs), IdentityProbes: probes}
	}
	return out
}

type GCView struct {
	KeepLastCheckpoints int    `json:"keep_last_checkpoints"`
	KeepRunsFor         string `json:"keep_runs_for"`
	KeepRestoresFor     string `json:"keep_restores_for"`
}

type DiffView struct {
	Algorithm string `json:"algorithm"`
}

type LocksView struct {
	Timeout string `json:"timeout"`
}

// DoctorView shows doctor's advisory settings. Each is a byte size or "off".
type DoctorView struct {
	StoreWarningSize       string `json:"store_warning_size"`
	WatchedRootWarningSize string `json:"watched_root_warning_size"`
}

// NewView projects a domain config into its string-rendered view. Slice fields
// are copied (an empty list as [], never null) so the view is a fully independent
// DTO: mutating it can never reach back into the source config's backing arrays.
func NewView(c config.Config) View {
	return View{
		Scope: ScopeView{
			Include:                arrayOf(c.Scope.Include),
			ExtraExcludes:          arrayOf(c.Scope.ExtraExcludes),
			EffectiveExcludes:      arrayOf(c.HistoryScanScope().Exclude),
			UseGitignore:           c.Scope.UseGitignore,
			UseAwaignore:           c.Scope.UseAwaignore,
			FollowSymlinks:         c.Scope.FollowSymlinks,
			SymlinkMaxDepth:        c.Scope.SymlinkMaxDepth,
			AllowSymlinkRootEscape: c.Scope.AllowSymlinkRootEscape,
		},
		History: HistoryView{
			ExtraExcludes: arrayOf(c.History.ExtraExcludes),
		},
		Hashing: HashingView{
			TrustMode:       c.Hashing.TrustMode.String(),
			MaxFileSize:     c.Hashing.MaxFileSize.String(),
			LargeFilePolicy: c.Hashing.LargeFilePolicy.String(),
		},
		Checkpoint: CheckpointView{
			StoreFileContents: c.Checkpoint.StoreFileContents,
			HashOnlyPatterns:  arrayOf(c.Checkpoint.HashOnlyPatterns),
			DiffContext:       c.Checkpoint.DiffContext,
			RenameDetection:   c.Checkpoint.RenameDetection,
		},
		Run: RunView{
			DefaultScope:          arrayOf(c.Run.DefaultScope),
			ExtraExcludes:         arrayOf(c.Run.ExtraExcludes),
			EffectiveExcludes:     arrayOf(config.EffectiveRunExcludes(c.Scope.ExtraExcludes, c.Run.ExtraExcludes)),
			UseGitignore:          c.Run.UseGitignore,
			UseAwaignore:          c.Run.UseAwaignore,
			EnvAllowlist:          arrayOf(c.Run.EnvAllowlist),
			EffectiveEnvAllowlist: arrayOf(runcache.EffectiveEnvNames(runtime.GOOS, c.Run.EnvAllowlist)),
			InjectedEnv:           injectedEnvAssignments(),
			TTL:                   c.Run.TTL.String(),
			MaxStdoutSize:         c.Run.MaxStdoutSize.String(),
			MaxStderrSize:         c.Run.MaxStderrSize.String(),
			CaptureOutput:         c.Run.CaptureOutput,
			CacheFailedRuns:       c.Run.CacheFailedRuns,
			ExtraEffectRoots:      arrayOf(c.Run.WatchedEffectRoots),
			EffectiveEffectRoots:  arrayOf(config.EffectiveEffectRoots(c.Run.WatchedEffectRoots)),
			Validation:            validationViews(c.Run.Validation),
			RequiredEnv:           requiredEnvViews(c.Run.RequiredEnv),
		},
		GC: GCView{
			KeepLastCheckpoints: c.GC.KeepLastCheckpoints,
			KeepRunsFor:         c.GC.KeepRunsFor.String(),
			KeepRestoresFor:     c.GC.KeepRestoresFor.String(),
		},
		Diff: DiffView{
			Algorithm: c.Diff.Algorithm.String(),
		},
		Locks: LocksView{
			Timeout: c.Locks.Timeout.String(),
		},
		Doctor: DoctorView{
			StoreWarningSize:       c.Doctor.StoreWarningSize.String(),
			WatchedRootWarningSize: c.Doctor.WatchedRootWarningSize.String(),
		},
		UI: UIView{
			Time: c.UI.Time.String(),
		},
	}
}

// arrayOf copies a list slot for the view. Every list slot of the view is a
// required array, so an empty list projects as [] and never null; this happens here
// at the projection boundary, leaving the config's own empty/absent values alone.
// The copy also keeps the view independent of the source config's backing arrays.
func arrayOf(items []string) []string {
	return append([]string{}, items...)
}

// injectedEnvAssignments renders the fixed facts awa injects into an executed child in
// NAME=VALUE form, from the same domain owner the run path uses. It is derived, never
// configured, so it carries no origin layer.
func injectedEnvAssignments() []string {
	facts := runcache.InjectedEnvFacts()
	out := make([]string, 0, len(facts))
	for _, f := range facts {
		out = append(out, f.Assignment())
	}
	return out
}
