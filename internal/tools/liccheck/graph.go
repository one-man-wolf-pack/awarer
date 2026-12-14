package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
)

// releaseTargets is the GOOS/GOARCH matrix the licence audit must cover, in a fixed
// canonical (sorted) order so output is deterministic.
//
// It is a short literal, deliberately not derived. `.goreleaser.yaml` owns what is
// actually built and published and the justfile's cross-build list is early compile
// feedback; this list owns licence reachability. Nothing synchronizes the three,
// because each fails at its own consequence boundary — a divergence shows up as
// missing legal evidence here and as a missing artifact there, and a parser tying
// them together would add a fourth authority rather than remove one.
var releaseTargets = []string{
	"darwin/amd64",
	"darwin/arm64",
	"freebsd/amd64",
	"linux/amd64",
	"linux/arm64",
	"windows/amd64",
}

// goModule is the module under audit together with the module cache its offline
// reads use. The two travel together so that no `go` invocation of the audit can run
// against a cache other than the one preparation filled.
type goModule struct {
	root     string
	modCache string
}

// openModule locates the module root and asks Go where its module cache is.
func openModule(ctx context.Context) (goModule, error) {
	root, err := moduleRoot()
	if err != nil {
		return goModule{}, err
	}
	modCache, err := moduleCache(ctx, root)
	if err != nil {
		return goModule{}, err
	}
	return goModule{root: root, modCache: modCache}, nil
}

// moduleCache returns the effective GOMODCACHE as `go env` resolves it for the
// preparation commands: GOMODCACHE when set, otherwise derived from GOPATH, each taken
// from the process environment before the Go environment file. The audit's own commands disable the
// environment file (GOENV=off), so without this they would read the default cache
// while preparation filled the configured one, and the missing-cache hint would name a
// preparation that cannot help.
//
// Only the location is taken from the environment file; it selects where the pinned
// bytes are looked up, not which modules are selected or which bytes are trusted —
// identities and reviewed digests still decide that. The query fetches nothing: the
// local toolchain answers it and module lookup is off. A failed or unusable answer is
// an error, never a fallback to another directory.
func moduleCache(ctx context.Context, root string) (string, error) {
	env := withEnv(os.Environ(), map[string]string{"GOTOOLCHAIN": "local", "GOPROXY": "off"})
	cmd := exec.CommandContext(ctx, "go", "env", "GOMODCACHE")
	cmd.Dir = root
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("locating the module cache: go env GOMODCACHE: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	// Only the line terminator is framing; anything else, including trailing spaces, is
	// part of the directory name Go selected.
	dir := strings.TrimSuffix(stdout.String(), "\n")
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("locating the module cache: go env GOMODCACHE reported %q, want an absolute path", dir)
	}
	return dir, nil
}

// withEnv returns base with every variable named in set replaced by its fixed value.
// Names compare as the host OS compares them: on Windows "GoProxy" is the same
// variable as GOPROXY, and Go honours whichever duplicate comes last.
func withEnv(base []string, set map[string]string) []string {
	return overrideEnv(base, set, runtime.GOOS == "windows")
}

// overrideEnv is withEnv with the OS name rule explicit, so either rule can be tested
// on any host. Every base entry whose name matches a fixed one is dropped, whatever its
// spelling; the rest are kept as they are.
func overrideEnv(base []string, set map[string]string, foldCase bool) []string {
	name := func(kv string) string {
		// A Windows name may itself start with '=' (the per-drive "=C:" entries).
		n := kv
		if i := strings.IndexByte(kv[min(1, len(kv)):], '='); i >= 0 {
			n = kv[:i+min(1, len(kv))]
		}
		if foldCase {
			return strings.ToUpper(n)
		}
		return n
	}
	fixed := make(map[string]bool, len(set))
	for k := range set {
		fixed[name(k)] = true
	}
	out := make([]string, 0, len(base)+len(set))
	for _, kv := range base {
		if !fixed[name(kv)] {
			out = append(out, kv)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(set)) {
		out = append(out, k+"="+set[k])
	}
	return out
}

// goEnv returns a child environment for a `go` invocation targeting goos/goarch, with
// the audit's hermetic policy applied over the current environment. The signature is
// deliberately narrow — the only inputs are the required target values and the module
// cache location — so a caller cannot pass GOWORK, GOPROXY, GOFLAGS, or any other
// setting that would weaken the compliance invariants. The policy pins,
// non-overridably:
//
//   - GOWORK=off             — ignore any workspace file that could change selection
//   - GOFLAGS=-mod=readonly  — never let a check mutate go.mod/go.sum
//   - GOENV=off              — ignore the user go env file
//   - GOTOOLCHAIN=local      — never auto-download a different toolchain
//   - GOPROXY=off            — offline: evidence is the pinned modules already present
//   - GOMODCACHE=modCache    — the cache preparation filled (see moduleCache)
//   - GONOPROXY=, GOPRIVATE= — no module is exempt from GOPROXY=off; an exempt one
//     would be fetched directly from its version control host
//   - CGO_ENABLED=0          — match the pure-Go release build mode
//   - GOAMD64=v1             — baseline amd64 instruction set
//   - GOARM64=v8.0           — baseline arm64 instruction set
//   - GOEXPERIMENT=          — the toolchain's own defaults, no ambient experiment set
//   - GOFIPS140=off          — the standard crypto implementation
//
// A compliance gate must be reproducible and offline: an inherited GOWORK, GOFLAGS,
// GOENV, or proxy setting could otherwise change build tags, module selection, or
// replacements, or download missing data mid-gate.
//
// The last four pins earn their place for a different reason than the rest: they
// change the instructions emitted rather than which sources are selected, so a leaked
// GOAMD64=v3 would yield a release that simply does not run on the hardware the
// project claims to support, while the module graph, version stamp, and checksums all
// stay consistent with it. Nothing downstream inspects them, which is precisely why
// they are fixed here.
//
// GOEXPERIMENT is pinned empty rather than to "none": empty means the toolchain's
// defaults, whereas "none" would additionally switch off experiments that are on by
// default and is therefore its own deviation from the shipped toolchain.
//
// Module download is a prerequisite (like compilation) run before the gate, not
// during it, so GOPROXY=off makes a missing module fail closed instead of fetching.
func goEnv(goos, goarch, modCache string) ([]string, error) {
	if !validEnvValue(goos) || !validEnvValue(goarch) {
		return nil, fmt.Errorf("GOOS and GOARCH must be non-empty, space-free values (got %q/%q)", goos, goarch)
	}
	if !filepath.IsAbs(modCache) {
		return nil, fmt.Errorf("the module cache must be an absolute path (got %q)", modCache)
	}
	// Fixed policy — applied over the ambient environment so nothing in it can win.
	return withEnv(os.Environ(), map[string]string{
		"GOWORK":       "off",
		"GOFLAGS":      "-mod=readonly",
		"GOENV":        "off",
		"GOTOOLCHAIN":  "local",
		"GOPROXY":      "off",
		"CGO_ENABLED":  "0",
		"GOAMD64":      "v1",
		"GOARM64":      "v8.0",
		"GOEXPERIMENT": "",
		"GOFIPS140":    "off",
		"GOMODCACHE":   modCache,
		"GONOPROXY":    "",
		"GOPRIVATE":    "",
		"GOOS":         goos,
		"GOARCH":       goarch,
	}), nil
}

// validEnvValue reports whether a GOOS/GOARCH value is non-empty and free of spaces
// and separators that would corrupt the environment entry.
func validEnvValue(v string) bool {
	return v != "" && !strings.ContainsAny(v, " \t\n=")
}

// prepareHint names the preparation that supplies everything this tool reads, and
// nothing more. The two commands fill different halves of the module cache: `go mod
// download` extracts the source of every module a build needs, while only loading the
// module graph (`go list -m all`) fetches the go.mod files of the rest of the graph,
// without which `go list -m` cannot even start offline. Neither changes go.mod or
// go.sum. It is phrased as a condition because it is appended to every go failure,
// and not every one is a missing cache entry: a go.sum that lacks a checksum fails the
// same way offline, and that is a change to review, not a cache to prepare.
const prepareHint = "if the module cache is not prepared, run `go mod download` and `go list -m all` " +
	"(network needed once; `just test`, `just check` and `just release-gate` do this themselves)"

// runGo executes `go args...` in the module root under the hermetic audit environment,
// returning stdout. A failure with GOPROXY=off usually means the module cache is not
// prepared, so go's own error is surfaced along with the preparation that supplies it
// and the cache it must fill.
func runGo(ctx context.Context, gm goModule, goos, goarch string, args ...string) ([]byte, error) {
	env, err := goEnv(goos, goarch, gm.modCache)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = gm.root
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("go %s: %w: %s (module cache %s; %s)",
			strings.Join(args, " "), err, strings.TrimSpace(stderr.String()), gm.modCache, prepareHint)
	}
	return stdout.Bytes(), nil
}

// listedPackage is the subset of `go list -json` package output the audit needs.
type listedPackage struct {
	Standard bool
	Module   *listedModule
}

// listedModule is the subset of a `go list` module record the audit needs. The same
// shape serves the package stream and `go list -m -json all`.
type listedModule struct {
	Path    string
	Version string
	Main    bool
	Dir     string
	Replace *listedModule
}

// observed is a production module the audit saw in the graph, with the release
// targets whose compiled package closure selected it.
type observed struct {
	module  moduleID
	targets []string
}

// productionModules returns the non-standard, non-main modules linked into
// ./cmd/awa for one target. This is the whole graph model: `go list -deps -json`
// already reports the compiled closure with each package's module, version, and
// replacement, so there is nothing left to derive.
func productionModules(ctx context.Context, gm goModule, target string) ([]moduleID, error) {
	goos, goarch, _ := strings.Cut(target, "/")
	out, err := runGo(ctx, gm, goos, goarch, "list", "-deps", "-json", "./cmd/awa")
	if err != nil {
		return nil, fmt.Errorf("production graph for %s: %w", target, err)
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	seen := make(map[string]moduleID)
	for {
		var p listedPackage
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			return nil, fmt.Errorf("decoding go list output for %s: %w", target, err)
		}
		if p.Standard || p.Module == nil || p.Module.Main {
			continue
		}
		id, err := identityOf(p.Module)
		if err != nil {
			return nil, err
		}
		seen[id.path] = id
	}
	mods := make([]moduleID, 0, len(seen))
	for _, id := range seen {
		mods = append(mods, id)
	}
	sort.Slice(mods, func(i, j int) bool { return mods[i].path < mods[j].path })
	return mods, nil
}

// collectProduction folds the per-target production graphs into one union keyed by
// module path. A module selected on only one target is preserved with just that
// target: the union never drops a single-target production obligation. A module that
// resolves to different identities on different targets fails closed rather than
// letting either identity stand for both.
func collectProduction(ctx context.Context, gm goModule, targets []string) (map[string]*observed, error) {
	if len(targets) == 0 {
		return nil, fmt.Errorf("no release targets to collect")
	}
	union := make(map[string]*observed)
	for _, target := range targets {
		mods, err := productionModules(ctx, gm, target)
		if err != nil {
			return nil, err
		}
		for _, mod := range mods {
			cur, ok := union[mod.path]
			if !ok {
				union[mod.path] = &observed{module: mod, targets: []string{target}}
				continue
			}
			if cur.module.String() != mod.String() {
				return nil, fmt.Errorf("module %q resolves to conflicting identities across targets: %s vs %s",
					mod.path, cur.module, mod)
			}
			cur.targets = append(cur.targets, target)
		}
	}
	for _, om := range union {
		sort.Strings(om.targets)
	}
	return union, nil
}

// identityOf builds a module identity from a go list module record, applying any
// replacement Go reported. A module@version replacement is reproducible and
// supported; a local filesystem replacement (no version) is host-dependent and not
// reproducible, so the audit fails closed rather than recording an unreproducible
// identity.
func identityOf(m *listedModule) (moduleID, error) {
	base, err := newModuleID(m.Path, m.Version)
	if err != nil {
		return moduleID{}, err
	}
	if m.Replace == nil {
		return base, nil
	}
	if m.Replace.Version == "" {
		return moduleID{}, fmt.Errorf("module %s is replaced by a local path %q; local replacements are not supported in the release audit", m.Path, m.Replace.Path)
	}
	return base.withReplacement(m.Replace.Path, m.Replace.Version)
}
