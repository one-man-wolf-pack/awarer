# awa run — deterministic run cache

```text
awa run [flags] -- <command> [args...]
```

`awa run` executes a command and records its output and observed state. A run
that left that state unchanged can become reusable: a later run with the same
key replays the stored result instead of executing the command. Unchanged
observed state is necessary, not sufficient: a replay says nothing about inputs
the key does not cover.

## Result model

- `hit` — a stored result was replayed; the command did not execute.
- `miss` — the command executed; the result may be stored if cacheable.
- `uncached` — the command executed but the result was not made reusable.

A hit or miss returns the wrapped command's own exit code. Stdout and stderr are
captured separately; their interleaving is neither recorded nor promised.
Outside `--json`, `--display full` writes each stream's exact bytes, complete
stdout before complete stderr; other displays and JSON claim no full byte
replay.

## Cache key

The key covers the command, the run input scan (files the command could read),
the working directory relative to the project root, and the relevant
environment. Another starting directory is another key; make it explicit:

```text
awa run --cwd ./packages/api -- npm test
```

Not covered, so no basis for trusting a replay: Git metadata (HEAD, index,
refs), files outside the root (unless an explicitly allowed symlink escape scans
a target), network, clocks, home config, and the toolchain behind the
executable, keyed by path and metadata only (a version-manager shim keeps its
key). An [identity probe](validation.md) keys only what it prints. When a result
depends on these, `--record` runs the command again; it does not widen what awa
observes.

## Trust mode

The trust mode sets how closely the input scan compares files and is part of
the key. Set it with `[hashing].trust_mode`, or per invocation with the global
`--trust-mode <mode>` or the `--strict` shorthand:

- `normal` — the default balance of hashing and stat signatures.
- `strict` — always hash content, never trust size and modification time. Use
  it when content may change without its metadata.
- `fast` — stat-only comparison. It can miss a same-size, same-mtime rewrite, so
  its runs are recorded but never reusable (`fast-trust-mode`).

## Mutation guard

A mutating execution is still recorded as history. Only a run that left its
required observed state unchanged — inputs and watched roots, minus what a
matched validation policy waives — becomes reusable, by default a failed one
too: its replay is the same failure. `--no-cache-failures` or
`cache_failed_runs = false` declines that; `--refresh` re-checks.

The before/after observations show that observed state changed during the
run, not which process wrote it: an edit made elsewhere meanwhile gives the same
verdict. Unchanged endpoints do not rule out a write that was undone or happened
outside the observed scope.

## Effect observation

`awa run` also watches generated-output roots with a bounded stat signature:
every *baseline* exclude, such as `node_modules` and `target`; `build`, `dist`,
`out`, and `coverage`, which the input scan still sees; and any
`[run].extra_effect_roots`. `.awa/` and `.git/` are neither scanned nor watched.

Deleting or changing watched state after a reusable run misses
(`effect-state-differs`); a root that cannot be observed safely is never
reusable (`effect-state-unavailable`). An exclude you add yourself is not
watched: see "Effect roots vs excludes" below.

## Latency diagnostics

A note appears only for a cause awa can name, past the interactive threshold,
at most two per invocation; neither is a misconfiguration or can be disabled:

- `large-effect-root` (`run.effect-observation`, hint `record-mode`, absent
  under `--record`) — a watched generated-output root dominated state observation.
- `full-input-rehash` (`run.input-observation`, hint `review-run-scope`) — reading
  the inputs was slow enough to notice; a hit pays it too.

Both appear on `run`, `run explain`, `run ls`, and `status` (JSON:
`data.diagnostics.performance[]`); text, counts, and safe responses:
[awa help troubleshooting](troubleshooting.md).

## Display and flags

`--display` changes only terminal output, never capture, the key, or the exit;
the other flags change execution or caching:

```text
--display full            default; stream/replay the full output
--display summary         metadata plus a short excerpt
--display tail:<n>        the last n lines
--display none            awa diagnostics only, no command output
--refresh                 ignore any existing hit, publish a fresh result
--no-cache                neither read nor write the cache
--no-cache-failures       execute, but do not cache a failed result
--allow-skipped-inputs    allow caching when the input scan skipped files
--cwd <path>              set the execution directory (part of the key)
```

## Stdin

A terminal or the null device gives the command no input. `--allow-tty` passes
either through, and piped or redirected input is passed through; both are
unkeyed, so the run is not reusable (`stdin-not-keyed`).

`--stdin null` gives the command EOF whatever awa's input is, and keys the run
as if its input were the null device. Use it only when the command reads no
input. awa leaves its own input unread, so an upstream producer may block or get
a broken pipe. Not with `--allow-tty`.

## Footer and inline diagnosis

Each execution or hit ends with a stderr footer:

```text
awa run: record-only 1a2b3c4d5e6f exit=0 duration=1.2s cwd=.
inspect: awa run show <full-run-id> --tail 200
```

The summary names the state (`stored`, `hit (replay)`, `record-only`,
`uncached`), short id, exit, duration and cwd, plus `not-reusable(<reason>)`
for a technical reason; only `--record`/`--no-cache` show `record-only` alone.
A tail is a window, not the full or permanent log; an unrecorded run gets no
`inspect:`. Lines appear only as needed: validation/probe facts, truncation,
skipped inputs, a mutation warning with `compare:`, and a nearest-run diagnosis
ending in `awa run ls --near`, or `run show <id> --tail 50` for a deliberate
recording. For a stored run's reuse now,
`awa run explain --from-run <id> --to-now` uses today's config and environment,
not the past mode or decision, and runs no probes.

## Why a run is not reusable

The footer, `run ls`, `run explain`, and stored runs name the cause with a
closed token; switch on the token, not on prose. Validation-policy and
identity-probe causes (`external-facts-*`) are in
[awa help validation](validation.md).

The observed state no longer matches what was recorded:

```text
input-tree-differs        the input tree changed (the only one with a path sample)
mutated-state             observed state changed during the run
effect-state-differs      watched generated output changed or was deleted
effect-state-unavailable  a watched root could not be observed safely
fast-trust-mode           observed under fast trust; recorded, never reusable
```

A recorded key fact no longer matches:

```text
expired                   older than the run TTL
env-mismatch              an allowlisted environment fact differs
cwd-mismatch              the execution directory differs
config-mismatch           another keyed fact differs (scope, trust mode, ...)
platform-mismatch         recorded on a different OS or architecture
```

The stored evidence cannot be replayed honestly:

```text
payload-missing           the stored output is absent or fails its hash
corrupt                   the stored metadata could not be decoded
post-scan-failed          the post-run observation scan failed
```

Policy declined to make the run reusable:

```text
non-cacheable-policy      caching was forbidden for this invocation
record-only               captured as supervised history, never offered
no-cache                  ran without reading or writing the cache
stdin-not-keyed           piped or tty stdin is not part of the key
skipped-inputs            the scan skipped inputs without the allow flag
capture-disabled          output capture was off, so nothing was stored
failed-not-cached         the command failed and policy declines to cache it
```

## Inspect and explain

```text
awa run log --command <text>  execution history, any reuse state, newest first
awa run show <run-id>         metadata only: exit, reuse, stream byte counts
awa run show <run-id> --tail 200   captured output; or --stdout, --stderr
awa run ls                    runs reusable for the current state
awa run ls --near             also recent non-reusable runs and why
awa run explain --stdin null -- <command>   decision, no run (--stdin null: no input)
```

`run ls` and `run explain` assess reuse now, not history. A run missing from
`ls` is still in `run log`; a failed or record-only run is read without any
cache-policy change. `--last` instead of an id selects the
newest run. Finding and reading runs: [awa help inspect](inspect.md).

None of these runs identity probes. If [validation policy](validation.md)
probes are approved but have not run, explain says `incomplete` with no key
unless another rule decides, and `run ls` lists the run as unassessed: unknown,
not a miss. With `--json`, `run ls` and `run explain` share one near-miss shape;
see [awa help json](json.md).

An unmet [`[[run.required_env]]`](privacy.md) makes `awa run` exit 1 before
probes, observation, cache lookup, replay or execution; explain says `refused`
(`env-requirement-unmet`), `run ls` not reusable.

## Evidence and privacy

Captured stdout/stderr is stored verbatim and never redacted, so a printed
secret is stored. Output over the capture limit is stored truncated, and the
footer, replay, and `run show` state the omitted byte count. The child gets
only the built-in baseline (locale unchanged), `env_allowlist`, names a
matching `required_env` requires, and `AWA_RUN=1`, all keyed; passed values
are stored only as a redacted identity. See
[awa help privacy](privacy.md).

<!-- awa:include effect-vs-exclude -->

## See also

- [awa help record](record.md)
- [awa help refs](refs.md)
- [awa help ignores](ignores.md)
- [awa help config](../reference/configuration.md)
