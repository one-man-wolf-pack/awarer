# awa exit codes: meanings and diagnosis

awa returns stable process exit codes so scripts and agents can branch on them:

```text
0    success
1    generic awa command failure
2    usage error (unknown or empty command, unknown flag, bad flag value)
3    a requested thing does not exist: the project root, a config file, or
     something the invocation named — an unmatched id prefix, an out-of-range
     @-N, an unknown run or restore id, or an observation awa does not have
4    configuration present but invalid
5    awa's local state needs an action (corruption, or an unrepaired finding)
6    a required lock could not be acquired in time
130  interrupted (Ctrl+C / SIGINT) before authoritative state was published
```

The awa-owned range is 0-6, plus 130 for interruption; every code is produced by
a real command path. A comparison that finds differences exits 0, not 1.
`awa run` is separate: it returns the wrapped command's own code, which can
overlap 1-6 (see "Wrapped children" below).

## What to do about each

```text
1    read the message: it names what failed
2    fix the invocation; the message names the flag or argument
3    read the message: it names what was not found. For a project, run
     'awa init' or point at it with --root <path>; for something the
     invocation named, check it exists — 'awa log -n 5' for checkpoints,
     'awa run log' for runs ('run ls' lists only runs reusable now)
4    run 'awa config validate' — it names the layer and the key
5    run 'awa doctor', then 'awa doctor --repair'; read the findings before
     assuming damage; for a cached run with corrupt stored output, see
     "A cached result that cannot be replayed" below
6    another awa process holds the lock: retry, check [locks].timeout, or look
     for a stale-lock finding in 'awa doctor'
130  nothing authoritative was published; re-run — but read the message first,
     it names anything the stopped command left behind
```

Longer decision paths for each of these live in
[awa help troubleshooting](troubleshooting.md).

Note that a diagnostic command's exit status is its verdict, not an awa failure,
and two commands read the table more precisely than the one-line meanings above:

- `awa doctor` exits 5 for unrepaired errors **and** for unrepaired repairable
  findings, so a 5 can mean "there is a safe mechanical fix waiting" rather than
  damaged data. `awa run explain` is the opposite case: it executes nothing, so
  it never reports a cache verdict as a non-zero code — a non-zero exit from it
  is always awa refusing to answer (no project, invalid config, bad invocation),
  never "this would miss". `--last` skips runs with corrupt metadata and says
  so, but a run named by `--from-run` (or one that turns corrupt after `--last`
  picked it) cannot define the current invocation, so explain exits 5 with no
  output document; a corrupt entry under an established current key is still
  the exit-0 verdict `corrupt`.
- Code 6 is for a command that could not do its job without the lock. `awa gc`
  answers two different lock questions. A writer's lock suppresses its whole
  destructive pass — nothing is deleted, the obstruction is reported as a blocked
  candidate, and it exits 0 as a normal "try again later". A second gc competing
  for the exclusive collector lease is the ordinary case instead: it waits out
  `[locks].timeout` and exits 6. So neither "gc met a busy lock" nor "gc exited 0"
  implies anything was reclaimed.

## A cached result that cannot be replayed

When the cached run `awa run` selects has stored output that fails verification,
it exits 5 without running the wrapped command (approved identity probes may
already have run), names the run, and leaves the record in place. `awa doctor`
reports it as `run-payload-corrupt`, which `--repair` cannot fix. When a fresh
execution is appropriate, repeat the same invocation with `--refresh`: it
bypasses replay and runs the command again, but does not repair the old record.
`awa run show <id>` still shows its metadata; the corrupt stream itself is not
promised readable. Removing it with `awa run rm <id>` is a separate, destructive
choice that `--refresh` does not need.

## Interruption

Ctrl+C cancels the in-flight operation through one root context: a lock wait,
the worktree scan, checkpoint blob storage, git subprocesses, GC sweep, streamed
JSON, and any `awa run` child all stop. No reusable cache hit, checkpoint, cache
pointer, or GC deletion is published from incomplete work. Non-`awa run`
commands exit 130, including one stopped while it waits for a lock: 6 is only
the configured `[locks].timeout` running out. `awa run` instead passes through
its killed child's signal-derived code (e.g. 137) and records the interrupted
run only as a non-reusable post-scan-failed history entry that can never replay.

Nothing awa owns needs cleaning up by hand afterwards. An interrupted `awa checkpoint`
may leave blobs no checkpoint references, which `awa gc` reclaims, and an
`incomplete-checkpoint-publication` finding that `awa doctor` reports (exit 5)
until `awa doctor --repair` removes it. What a command wrote into paths YOU
named is a separate question, and re-running answers it for all but one of them: an
interrupted `awa restore` leaves the worktree part-way and re-plans from what is
there now. `awa docs export` is the exception, because its rule is that the
destination must not exist: interrupted after it created that directory, it leaves
it, names it, and tells you to remove it — the directory holds no `manifest.json`,
so it is not a valid export, and the next run refuses the path rather than resuming
into it.

## A lock awa could not release

A command that cannot release a lock it held reports it as an awa failure even when
its work succeeded: exit 1 when nothing else failed, or the exit of its own failure
with the release failure added to the message. Nothing it already did is undone. The
message names it — the published checkpoint, the recorded run and its command's exit,
the removed runs, the applied restore and its recovery reference, the repairs or gc
deletions — so do not re-run a side-effecting command blindly. For `awa run` the exit
is awa's 1, not the command's; `awa run log` keeps the command's own exit. Its
`--display` view still prints, without the usual footer. An interrupted (130) or
timed-out (6) lock wait keeps its exit and still names a lock it could not release,
and a failed or interrupted `awa doctor --repair` names the repairs it completed.
`--json` prints no document. `awa doctor` reports the lock left behind as stale once its owner
has exited, and `awa doctor --repair` removes it; on Windows a left-behind `restore.lock` is
instead reclaimed by the next `awa restore --apply`.

## Work that completed before awa failed

A failure after the work itself completed does not undo it. That covers failing to
record an `awa run` whose command already ran, and failing to deliver the output a
command promised — the wrapped command's live or replayed output, its `--display`
tail or summary, the JSON document, the checkpoint or restore report. It is an awa
failure: exit 1, or the exit of an earlier awa failure such as 5 for a corrupt
store, never the wrapped command's own exit. The message names what completed —
the command's own exit or signal, the recorded or replayed run, the published
checkpoint, the applied or partial restore and its recovery reference — so read it
before re-running anything that has side effects. A run named as recorded is in
`awa run log`. When recording failed, the message says no run record is confirmed
and names no run id; an id awa allocated for a record it could not publish is not
a stored run. If awa could not learn how the command ended, the message says only
that it started: its exit is unknown, and nothing is recorded. Output that could
not be delivered is named as such. Some of it may never have reached you, and the
stored record, when there is one, keeps what was captured. A requested tail or
summary still prints, without the usual footer. Under `--json` stdout is empty
when the failure came before the document, and `partial output:` on stderr marks
one that broke off part-way.

## Wrapped children

`awa run` is special: when the wrapped command actually executes, or a cache hit
is replayed, awa returns the wrapped command's own exit code rather than an awa
code; a replayed failure returns its stored non-zero code. A failure to record
the run, or to deliver its output or awa's own, is still
reported as an awa error, as described above.

Because a wrapped child may exit with a code that overlaps awa's 1-6 range, `$?`
alone cannot distinguish an awa-origin failure from a child result. What settles
it under `--json` is the *presence of the run envelope*: an awa-origin failure is
reported on the error path with an awa code and never as a run envelope, so a
document with `data.run.exit_origin` (always `"child"`) is by construction a child
result. Without `--json`, `awa run log` identifies the execution.

## See also

- [awa help run](run.md)
- [awa help json](json.md)
- [awa help troubleshooting](troubleshooting.md)
- [exit-code reference](../reference/exit-codes.md)
