# coding, review, specification, and fix loops

This page is about structure: which awa commands to run, in what order, so that a
multi-step task keeps an honest record of what changed and what was verified.
The individual commands are documented on their own pages; what follows is how
they compose.

## Pick a baseline and keep it

Every comparison needs a baseline. The default one is `latest`, the newest
checkpoint — and `latest` is shared project-local state, not your private
bookmark. It moves whenever any agent or user runs `awa checkpoint`, including
in another terminal.

For anything longer than a single edit, capture the id instead:

```text
awa checkpoint -m "<specific-checkpoint-message>"
awa changes <checkpoint-id>..now
awa diff <checkpoint-id>..now
```

`<specific-checkpoint-message>` is the short description of this baseline;
`<checkpoint-id>` is the id `awa checkpoint` printed (a unique prefix is enough).
Using the explicit range means another agent's checkpoint cannot silently move
what you are comparing against.

If a default baseline ever surprises you:

```text
awa log -n 5
```

## Coding loop

```text
awa checkpoint -m "<specific-checkpoint-message>"
awa changes
awa run -- <command>
```

Checkpoint before a meaningful change, make the change, review the delta, then
run the check you care about. `<command>` is your test, build, or lint
invocation. A second `awa run` of the same command can replay the stored result
instead of re-executing — only when the inputs, working directory, and keyed
environment are unchanged, and the first run did not mutate its observed state,
which is what made it publishable at all. That is necessary, not sufficient: a
replay says nothing about what awa does not observe, such as Git state or
unscanned files outside the project. For a check that depends on those,
`awa run --record` runs it again; it does not widen what awa observes. A failed
first run replays as the same failure under the default `cache_failed_runs`;
use `--refresh` to check again. Anything else is a miss, and a miss is
information rather than a fault: see [awa help run](run.md).

## Review loop: two passes

A review is finished only after both passes.

First pass — focused review memory. What changed since the baseline you chose:

```text
awa changes <checkpoint-id>..now
awa diff <checkpoint-id>..now
```

Second pass — the full current uncommitted surface, using the project's normal
review tooling (`git status`, `git diff`, or whatever this repository uses).

An empty first pass means only "nothing changed since that baseline". It is
never proof that the whole worktree has been reviewed, and a checkpoint delta is
not the same set of changes as the uncommitted git diff. In a git repository,
`awa changes` and `awa diff` name the current HEAD and add a note when the
baseline predates or diverges from it — after commits, rebases, or amends. That
note is context, not a fault: the comparison is still valid, but the delta may
not map onto current HEAD, which is exactly when the second pass matters most.

## Repeated fix loop

When a reviewer asks for several fixes in sequence, make each round
individually verifiable:

```text
awa checkpoint -m "<specific-checkpoint-message>"
awa run -- <command>
awa changes <checkpoint-id>..now
```

One checkpoint per fix request, with a message naming that request. Re-run the
same check after each fix. When a check that passed a moment ago no longer
reuses its earlier result, ask why rather than assuming breakage:

```text
awa run ls --near
awa run explain --stdin null -- <command>   # as the run: --stdin null only without input
```

Do not reach for `--refresh` or `--no-cache` to make a loop feel faster: a miss
is a statement about the current inputs, and an old successful run is not
reusable for state that changed. See
[awa help troubleshooting](troubleshooting.md).

## Specification and other long-running work

For work spanning many sessions, keep the id each anchor checkpoint prints. An
id never moves, so it stays a precise baseline no matter how many checkpoints are
created after it — unlike `latest`, which always names the newest one:

```text
awa checkpoint -m "<specific-checkpoint-message>"
awa changes <checkpoint-id>..now
```

Record the id wherever the work itself is tracked, alongside the message that
says what the anchor is — for example the identifier of the specification section
you are implementing.

To see the whole timeline rather than only checkpoints:

```text
awa log --all
```

That adds recorded runs and git commit boundaries as context markers. The commit
boundaries are markers only; they are not awa state references.

After committing a cycle, start a fresh checkpoint for the next one and inspect
what local evidence became redundant:

```text
awa gc --committed --dry-run
```

## Steps with side effects

A command that deploys, migrates, formats, or otherwise changes the worktree must
not be replayed from a cache. Record it instead, then inspect what observed state
changed while it ran (the comparison does not name the writer):

```text
awa run --record -- <command>
awa changes run:<id>:before..run:<id>:after
```

`<id>` is the run id the record printed. A recorded run always executes and never
becomes a reusable hit — that is the point of it.

## Repeated attempts

When the question is whether a check is stable, or which attempt failed, make
each attempt its own recorded run. In POSIX `sh`, for example:

```sh
for i in 1 2 3; do
  awa run --record -- <command>
  echo "attempt $i: exit $?"
done
```

Each attempt executes, prints its own run id and exit, and stays individually
readable:

```text
awa run log --command "<text>"   # one row per attempt, each with its exit
awa run show <run-id>            # that attempt's metadata
```

The loop's own exit is its last command's (`echo` here); a wrapper script may
succeed while an inner attempt failed. Judge each attempt by its own record.
awa does not group these runs, and an ordinary command does not need a loop
or a wrapper.

## Experiments with temporary inputs

A run keeps the command, exit status, and captured output, and the hash of each
observed input — not the input's bytes. When you will want to read a temporary
input again after it is reverted or deleted — a scratch project file, a probe, a
reduced test case — preserve that exact state before running the command. After
an optional baseline checkpoint, create or edit the temporary input first, then:

```text
awa checkpoint -m "<experiment-message>"     # the state the command will see
awa run --record -- <command>
awa diff <experiment-checkpoint-id>..now -- <path>   # later: what changed since
```

Each reference answers one question. The experiment checkpoint holds the input's
bytes, subject to its storage policy. The baseline was taken before the edit, so
it does not. The run holds the output and the identities it observed, so
`run:<id>:before` proves which content was present but cannot show it. Write
down the project, the run id, and the experiment checkpoint id together; ids are
local to that project's `.awa/` store, and `--last` only names whichever run is
newest. A small safe fixture or fragment kept with the work is an alternative to
the checkpoint.

Some inputs keep no bytes either way: excluded and protected paths, including
anything under `.awa/`, are outside input observation, so a probe kept there
contributes neither its content nor its hash to the run; hash-only paths such as
env files keep only their hash. Do not weaken
exclusion or hash-only rules to keep them. Retained bytes show what was present,
not what the command actually read. None of this is needed for an ordinary
command whose input you will not revisit.

## Several agents in one worktree

`.awa/` is shared project-local state, so concurrent agents see each other's
checkpoints and runs. Two habits keep that safe: always compare against an
explicit checkpoint id rather than `latest`, and give each checkpoint a message
specific enough that another agent can tell whose baseline it is. When a lock is
briefly held by another process, awa reports it rather than waiting forever; see
[awa help exit-codes](exit-codes.md).

## See also

- [awa help agents](agents.md)
- [awa help status](status.md)
- [awa help checkpoints](checkpoints.md)
- [awa help diff](diff.md)
- [awa help refs](refs.md)
- [awa help run](run.md)
- [awa help record](record.md)
