# awa run --record — supervised runs

```text
awa run --record [flags] -- <command> [args...]
```

Use `--record` for commands that must not be cached but whose execution still
matters: deployments, migrations, Ansible playbooks, formatters, long
validations, and anything whose log you may need later.

`--record` always executes the command. It never reads an existing cache hit and
never publishes a reusable hit. It captures stdout and stderr, the exit code or
terminating signal, duration, the working directory, the command line, and the
observed before/after state around the run — as durable history.

```text
awa run --record --display tail:200 -- ansible-playbook site.yml
awa run show --last --tail 500                 # its captured output
awa changes run:<id>:before..run:<id>:after    # what changed while it ran
awa run log                                    # every recorded run
awa log --all                                  # full timeline: checkpoints
                                               # plus recorded runs
```

Even an ordinary `awa run` records a mutating or failed execution as history;
only a clean, non-mutating run becomes reusable. Reach for `--record` when you
know up front that caching is unsafe but you still want durable evidence.

## Long-running and noisy commands

A recorded run is the better shape for a long deploy, migration, or full test
sweep than redirecting to a scratch file. Bound what reaches the terminal while
the full log is still stored:

```text
awa run --record --display tail:200 -- <command>
awa run --record --display none -- <command>
```

`<command>` is the invocation to supervise. `--display` affects this terminal
only — never what is captured, and never the exit code, which is the wrapped
command's own whenever the command actually ran (see
[awa help exit-codes](exit-codes.md) for the one awa-origin exception).
Interrupting a recorded run leaves a non-reusable history entry rather than a
partial result that could later replay.

## What a record proves, and what it does not

A record proves what that execution printed, when it ran, from which directory,
with which exit status, and how the observed state differed before and after it.

It does not prove that running the command again now would do the same thing,
and it is never a cache hit: a recorded run carries the reuse reason
`record-only` and is never offered for replay, however clean it was. Nor does it
capture anything awa does not observe — network services, databases, wall-clock
behavior, and files outside the project root are all outside the evidence.
It does not keep the bytes of input files either: the before/after states record
their hashes, which show what was present, not what the command read.

## Skipping generated directories in a recorded build

An artifact-producing build can spend much of its observation time walking its
own output. With `--record`, name exact directories whose watched-output
observation this recording skips:

```text
awa run --record --record-skip-effect-dir build/gen -- <build command>
```

The option is repeatable and needs explicit `--record`; `--no-cache` or
`--refresh` does not substitute. Each operand is a literal directory resolved
from the directory you invoke awa in (not the child's `--cwd`), confined to the
project, never the root or a `.git`/`.awa` path, and never a pattern or basename.
It may name a directory that does not exist yet. Only a real directory at that
path is skipped: a file or symlink there is observed as usual, and no link is
followed.

The skipped subtree is pruned from watched-output (effect) discovery and from the
before/after effect comparison, including inside an enclosing watched root;
everything else in those roots is observed as usual. It is effect-only: input
scope, scanning, and the before/after input states are unchanged, so it promises
no faster input scan. Exclude generated inputs with ordinary input policy (`[run]
extra_excludes`, `--exclude`). A validation policy keeps its own waivers and
replay meaning; the two are recorded and shown separately.

The run still executes and records normally and is never a cache hit or a replay
source; a later ordinary run observes the directory again. The footer, `awa run
show`, `awa run explain`, `awa run ls --near`, `awa status` and the nearest-run
diagnosis show the skipped set as an `omitted:` / `recorded omission:` line from
the record itself, whatever the config says today. As a candidate such a record
keeps its `record-only` reason and is never compared, scored or matched against
current watched state; the recording itself gets no nearest-run diagnosis. JSON
documents (`run`, `run show`, `run log`/`ls` rows, near-miss and explain
candidates) carry `record_effect_omissions` with `recording` (`record-only`),
`scope` (`effect-only`) and the full `dirs` list, separate from
`inputs.validation`; it is absent for every other run. awa claims nothing about
the skipped directories: not observed, not unchanged, not absent.

## Evidence of what changed

The observed before/after states are addressable — for every stored run, not only
a recorded one — which is how you check the effect rather than trusting the log:

```text
awa changes run:<id>:before..run:<id>:after
awa diff run:<id>:before..run:<id>:after
```

`<id>` is the run id printed in the footer. These states identify content but do
not store it, so `diff` shows a regular-file change as hash-only. Ignored and
protected paths are outside the observed scope, so a change confined to them does
not appear here; a probe kept under `.awa/` is not observed even when the run
executes it. To keep a temporary input readable, checkpoint it before the run: see
[awa help workflows](workflows.md).

## See also

- [awa help run](run.md)
- [awa help inspect](inspect.md)
- [awa help diff](diff.md)
- [awa help refs](refs.md)
- [awa help workflows](workflows.md)
