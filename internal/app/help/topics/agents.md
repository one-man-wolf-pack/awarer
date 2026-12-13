# awa for coding agents

Use awa for three things: retained execution results you can read again,
explicit worktree checkpoints, and reusable deterministic checks. No prior
project knowledge is needed; `awa --skill` prints this same page.

## Before the first capture

In an unfamiliar project, first know what awa sees, keeps, and passes on:

- Scope: the worktree, untracked and gitignored files included; `.awaignore`
  and config exclude paths, `.gitignore` only if config enables it
  ([awa help ignores](ignores.md)).
- Retention: `.awa/` keeps command lines, captured output verbatim, and
  checkpoint file contents. Do not commit it, and do not print secrets
  through a wrapped command; a secret file needs a hash-only or excluded path
  before it is captured ([awa help privacy](privacy.md)).
- Environment: a wrapped command gets only names awa's baseline or project
  config admit; `NAME=value awa run ...` sets a value but cannot admit `NAME`.

Setup review: [awa help maintenance](maintenance.md), not a check before each
command. Reading status, help, or evidence grants no authority:
initialization, config edits, probe grants, `doctor --repair`, `gc`, `run rm`,
and `restore --apply` remain explicit project or user decisions.

## Review the worktree

```text
awa status   # checkpoint, dirty summary, reusable/near runs, next commands
```

Before a meaningful change, checkpoint with a specific message:

```text
awa checkpoint -m "<specific-checkpoint-message>"
awa changes <checkpoint-id>..now
awa diff <checkpoint-id>..now [-- <path>]
```

Compare against the id `awa checkpoint` prints. Plain `awa changes` and
`awa diff` use `latest..now`; `latest` is shared and moves whenever anyone
checkpoints. `awa log -n 5` recovers an earlier id
([awa help checkpoints](checkpoints.md)).

A clean delta means only "no changes since that baseline"; before declaring
work ready, inspect the whole uncommitted worktree.

## Keep execution results

A wrapped run keeps its command, exit status, and captured output, failures
included. For a fresh result, record it; the run prints its id:

```text
awa run --record --stdin null --display tail:200 -- <command>
awa run log --command "<text>"   # earlier executions, newest first
awa run show <run-id>            # metadata only: exit, reuse, byte counts
awa run show <run-id> --tail 500 # captured output; or --stdout, --stderr
awa changes run:<run-id>:before..run:<run-id>:after   # what changed while it ran
```

`--stdin null` is only for a command that reads no input; drop it otherwise.
`--record` always executes and never becomes a reusable hit: use it for fresh
results and side effects (builds, generators, formatters). Its before/after
window shows what changed while it ran, not who wrote it.

A copyable paragraph for a project's agent instructions:

```text
A command run through awa keeps its argv, exit status, and captured output in
this project's local store. `awa run --record -- <command>` always executes;
plain `awa run -- <command>` may replay a stored result (`hit (replay)`): the
command did not run, and a replayed failure is still that failure. A replay
is no evidence about inputs awa does not observe: Git state, unscanned files
outside the project, the network, a tool version behind a stable path. When a
result depends on those, `--record` reruns the command; it observes no more.
Add `--stdin null` only for a command that reads no input.
Note the printed run id and use it to refer to that result; find earlier runs
with `awa run log --command <text>`. Rather than rerun to see output, use
`awa run show <run-id> --tail <n>` (plain `show` is metadata, with the exit)
or `awa run show <run-id> --grep <pattern>`; piping the live run can hide the
id and report the filter's exit. A tail is not all captured output; capture
can be truncated or disabled. Only names awa's baseline or project config
admit reach the command; `NAME=value awa run ...` cannot admit `NAME`. See
`awa help inspect` and `awa help privacy`.
```

A run id is local to this project's `.awa/` store: name the project with it.
No complete or indefinite log is promised. Trivial commands need no wrapper;
a justified rerun is fine.

## When something went wrong

- Lost output or id: do not rerun to see it. Find the run with
  `awa run log --command "<text>"` (`run ls` is current reuse, not history),
  read `run show <run-id> --tail <n>`. Over-limit, uncaptured, or expired
  bytes are unrecoverable ([awa help inspect](inspect.md)).
- Interrupted, completion unclear: before repeating effects, check
  `run log`/`run show` and the native process or tool state. A missing record
  does not prove it never ran; awa cannot wait on or resume a live process.
- A hit replays a stored result: the wrapped command did not run (approved
  probes may) and produced no artifact.
- An accidental rewrite: `awa restore <checkpoint-id> -- <path>` previews;
  `--apply` mutates, needs paths or `--all`, and refuses incomplete evidence;
  its `restore:<id>:before` undo reference expires
  ([awa help restore](restore.md)).

## Inputs you may need to read later

A run keeps each observed input's hash, not its bytes: `run:<id>:before` can
identify a temporary file but never show its text. When an experiment's input
must stay inspectable, make the change, then `awa checkpoint` before running,
or keep a safe fixture; an earlier checkpoint does not hold it. Note the
project, run id, and checkpoint id together. Most commands need none of this.

Excluded, protected, and hash-only paths keep no bytes, and a probe under
`.awa/` is not observed; do not weaken privacy to keep them. Retained bytes do
not prove the command read them. Steps: [awa help workflows](workflows.md).

## Reuse a deterministic check safely

Without `--record`, `awa run` still records the run; it can become a reusable
hit only if its observed inputs and watched output roots stayed unchanged,
which covers nothing unobserved. A failed run is reusable too by default; its
replay is the same failure: re-check with `--refresh`.

```text
awa run --stdin null --display tail:200 -- <command>
awa run ls                       # reusable now
awa run ls --near                # and why recent runs are not
awa run explain --stdin null -- <command>   # cache decision, no execution
awa run --refresh --stdin null -- <command> # force a fresh check
```

Piped or file stdin, usual in agent harnesses, is unkeyed and never reusable
(`stdin-not-keyed`).
A check whose build directory neither affects its result nor is needed after
a replay may use an exact [validation policy](validation.md).

Warnings are correctness signals:

- Do not use cache mode for non-idempotent commands or ones that read
  unobserved state: Git metadata, unscanned files outside the project, the
  network, a tool version behind a shim. A false hit skips real work; use
  `--record`, which reruns but observes no more ([awa help run](run.md)).
- A "skipped inputs" notice discloses unread inputs. The reuse verdict decides
  (`run ls`, `run explain`): `--allow-skipped-inputs` permits reuse but alone
  makes no hit. "Not cached" means the result was not made reusable.
- The execution directory is in the key; `--cwd <path>` pins it.
- A `large-effect-root` note explains slowness; changing `[run]` effect
  roots is a policy decision.

## Where to read more

`awa version`, `awa help topics`, and `awa docs export --output <directory>`
answer for the installed version, offline. For automation, use `--json`, not
human text ([awa help json](json.md)). Owning pages:

- getting the binary — [awa help install](install.md)
- a fresh project — [awa help quickstart](quickstart.md)
- review, fix loops, repeated attempts — [awa help workflows](workflows.md)
- reading the dashboard — [awa help status](status.md)
- slow, stale, blocked, or broken — [awa help troubleshooting](troubleshooting.md)

See also [awa help record](record.md) and [awa help exit-codes](exit-codes.md).
