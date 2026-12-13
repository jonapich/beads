---
title: Approval
description: Require your approval before agents start work on a new bead, with a per-project toggle and one review command.
---

Agents file beads faster than you can read them, and an agent that picks up a
bead you never asked for spends work on your behalf. **Approval** is a
per-project gate: with it on, every new bead starts pending, no agent can
claim it, and `bd ready` never lists it until you approve it.

<Note>
Approval is in this fork's default branch, not in an upstream release. See
[Fork Status](/reference/fork-status).
</Note>

## Turn it on

```bash
bd config set approval.required true
```

The key is per project (it writes `.beads/config.yaml`). With it on, `bd create`
(including `--file` and `--graph`), `bd q`, `bd todo add` and `bd create-form`
stamp every new bead: it gets the `needs-approval` label and the metadata
`approval=pending`, `approval_at` and `approval_by`. Children of an approved
epic start pending too.

These are not stamped:

- beads that carry an `awaiting_user.labels` label (by default `needs-decision`,
  `needs-spec`, `needs-design` and `needs-playtest`): they already wait for you
- wisps and infrastructure types (the ones `bd ready` skips, plus
  `types.infra`)
- beads made by `bd import`, a formula cook, or as the follow-up of
  `bd signoff --dispute`

A bead you want approved from the start takes `--approved`. Agents should pass
it only when you asked for that exact bead in your own words:

```bash
bd create "Fix the login redirect" --approved
bd q "Fix the login redirect" --approved
bd todo add "Fix the login redirect" --approved
bd create --graph plan.json --approved
```

`--approved` on `bd create --graph` covers every node of the plan, and
`bd create-form` takes it too. It records `approval=approved` and
`approval_note="approved at create"` and adds no label. It is ignored while the
toggle is off.

## Review

```bash
bd list --approval pending                 # what waits for you
bd approval bd-a1b2                        # one bead's state
bd approval bd-a1b2 bd-c3d4 --approve --note "go ahead"
bd approval bd-e5f6 --reject --note "not now"
bd approval bd-7c7c --revise --note "split the API part into its own bead"
bd approval bd-0a0a --request              # mark an open bead pending
```

`--approve`, `--reject`, `--revise` and `--request` take one or more ids and process them
in order. One failing id does not stop the rest, and the exit code is non-zero
if any failed. With `--json` they print one object per id:
`{"issue_id", "approval", "note", "error"}`. Pass one action per call.

`--reject` closes the bead with the reason `Rejected: <note>`, or
`Rejected by the user` without a note, and records `approval=rejected`. It does
not ask for a sign-off summary, whatever `signoff.types` says. Reopening a
rejected bead is the undo; it keeps `approval=rejected` (and `bd show` keeps
printing the `APPROVAL:` line), so follow it with
`bd approval <id> --approve` to make it ready to work, or `--request` to put it
back to pending. `--request` is also for beads that predate the toggle: it
marks an open bead pending.

`bd show` prints an `APPROVAL:` line for a pending, changes-requested or rejected bead, and
`bd show --context` carries the state. `bd prime` tells the next session how
many beads wait for approval, and, with the toggle on, that new beads start
pending.

## Sending a bead back

When you want the bead changed before you approve it, send it back instead of
rejecting it:

```bash
bd approval bd-7c7c --revise --note "split the API part into its own bead"
```

`--revise` needs `--note`, and works on any open bead. The bead stays open and
keeps the `needs-approval` label, so `bd ready` and `bd update --claim` skip it
as they skip a pending one. It records `approval=changes_requested`, and the
note goes in two places: `approval_note`, and a `bd-kind: user` comment written
as you, so the agent finds it with `bd comments <id> --kind user --last`.

`bd list --approval changes_requested` lists what the agents must rework, and
`bd prime` counts those beads next to the pending ones and tells the agent what
to do: read your note, edit the bead to match, then run
`bd approval <id> --request`. That puts it back to pending, in your queue.
Nothing returns it automatically, so an agent can make several edits first. You
can send it back again, approve it or reject it from either state.

### When you need to see something first

If you can't decide without seeing an artifact, say which one when you send the
bead back:

```bash
bd approval bd-7c7c --revise --note "need a capture to decide" --wait-on capture
```

`--wait-on` takes a link kind (`mock`, `capture`, `build`, and the rest of
`link.kinds`); `--wait-note "..."` adds a note. The bead records the wait, as
`bd update --wait-on` does, and `bd show` adds `waiting on capture` to its
`APPROVAL:` line. When the agent then links that kind, with
`bd link add bd-7c7c --file shot.png` or `--kind build --url ...`, the same
write ends the wait and puts the bead back to pending, in your queue, with the
artifact in its links. Agents should link the artifact last: the link is the
hand-back.

Only a wait named by `--revise` does this. A bare `--revise`, or a wait the
agent set itself with `bd update --wait-on`, still needs `--request`. Linking a
different kind, clearing the wait with `bd update --clear-wait`, or a closed
bead, return nothing. Approving, rejecting, `--request`, or sending the bead
back again without `--wait-on`, drops the wait.

## What the gate does

The `needs-approval` label is the gate, not the toggle:

- `bd ready` and `bd ready --claim` never return a bead that carries it, even
  after you turn the toggle off. Beads already pending stay pending until you
  approve them.
- `bd update <id> --claim` refuses such a bead and writes nothing. Other
  edits go through. For a bead you sent back, the refusal says so and names
  `bd approval <id> --request`.

The gate lives in the `bd` command line. It does not stop an agent that talks
to `bd serve` directly.

## Where the state lives

| Metadata key | Value |
|---|---|
| `approval` | `pending`, `changes_requested`, `approved` or `rejected` |
| `approval_at`, `approval_by` | when and by whom the state was last set |
| `approval_note` | the approval note, the rejection reason, or what to change |
| `approval_wait` | the link kind a `--revise --wait-on` named; linking it returns the bead to pending |
| `wait`, `wait_note`, `wait_at`, `wait_by` | the wait itself, the same keys `bd update --wait-on` writes |

The `needs-approval` label is added while a bead is pending or sent back for
changes and removed when it is decided, so label-based views see the same set.
