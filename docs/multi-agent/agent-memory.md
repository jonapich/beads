---
title: Agent Working Memory
description: Let agents that start cold read exactly the part of a bead they need, and leave stages, links, handoffs and claims on it for the next agent.
---

When a dispatcher hands a bead to a fresh agent, the bead is the agent's
whole memory: the plan, the decisions already taken, the mocks to match, and
what the last agent got through. Pasting a 50 KB epic into every prompt costs
tokens and loses detail. These commands keep the bead itself as the shared
memory between agents: reads that fetch one piece at a time, and structured
writes the next agent can read back. Everything accepts `--json`.

<Note>
These commands are in this fork's default branch, not in an upstream release.
See [Fork Status](/reference/fork-status).
</Note>

## Read one piece of a bead

`--field` prints one field raw, with nothing around it. `--section` prints
one markdown section: the heading line through the line before the next
heading of the same or a higher level.

```bash
bd show bd-a1b2 --field acceptance        # also: description, design, notes, title,
                                          # status, stage, labels, metadata, metadata.KEY
bd show bd-a1b2 --section "Step 2"        # searches description, design, notes, acceptance
bd show bd-a1b2 --field design --section "Risks"
bd show bd-a1b2 --field title --json      # {"id":"bd-a1b2","field":"title","value":"..."}
```

Section matching ignores case, prefers an exact heading over a prefix match,
and skips headings inside code fences. A missing section exits 1 and lists
the headings that do exist.

## Brief an agent that starts cold

`bd show --context` prints one compact bundle sized for a prompt:

```bash
bd show bd-a1b2 --context --max-chars 6000
```

```text
# bd-a1b2 [task P1 open] Add the stun mechanic
stage: code (since 2026-11-22T14:28:46Z) | labels: combat
parent: bd-9f00 [open] Combat epic

## description
...
## design
...
[truncated: bd show bd-a1b2 --field design]

## acceptance
...
## parent decisions (bd-9f00)
## Decisions
- stun and stagger share one formula
## deps
- bd-77c1 [closed] Hit detection
## children
- bd-a1b2.1 [open] Stun VFX
## links
- mock https://example.com/stun.png — v2
## comments (last 3 of 9)
- 2026-11-22 14:30 planner [handoff]: {"summary":"..."}
```

The bundle holds the bead's own text, its parent's decisions (a
`Decisions` section of the parent's notes, design or description, else the
parent's notes), dependencies and children by id, status and title, typed
links, metadata, and the last few comments (`--context-comments N`, default
3). When it would exceed `--max-chars` (default 8000), the longest parts are
cut first, so a long design never pushes out the acceptance criteria. Every
cut part ends with the command that prints it in full, and `--json` lists the
cuts under `truncated`.

## Stages

A stage records where a bead is in your pipeline, so an agent that replaces
a crashed one knows where to resume.

```bash
bd config set stage.values "scout,plan,code,test,review,verify,done"
bd update bd-a1b2 --stage code
bd list --stage review
```

A stage change writes three metadata keys: `stage`, `stage_changed_at`, and
`stage_at.<stage>` (the last time the bead entered that stage). The update
history records every change. With `stage.values` unset, any
`[a-z][a-z0-9_]*` name is accepted.

## Typed links

Mocks, artifacts, captures, commits and docs get their own links instead of
being buried in comments.

```bash
bd link add bd-a1b2 --kind mock --url https://example.com/stun.png --note "v2"
bd link list bd-a1b2 --json
bd link rm bd-a1b2 --url https://example.com/stun.png
bd list --has-link mock
```

Links are stored as metadata arrays named `link.<kind>`, each entry
`{url, note, at, by}`. Adding a URL that is already linked under that kind
updates its note. Allowed kinds come from `link.kinds`. `bd link <id1> <id2>`
still adds a dependency.

### Storing a capture file

A capture is a file (a screenshot, a recording) that lives next to the tracker
instead of at a URL. `--file` stores it and links it in one call:

```bash
bd link add bd-a1b2 --file shot.png --note "A) dark theme"
```

This copies `shot.png` into `captures/<id>/` under the tracker's beads
directory and adds a `capture` link to it, which also ends a
`--wait-on capture`. `--file` implies `--kind capture` and cannot be combined
with `--url`; it takes one file per call, so each capture gets its own note.

- **The tracker's directory, not the caller's.** The file lands where the
  tracker lives, so a call made from a linked git worktree (an agent's lane)
  writes into the main checkout's `.beads/captures/<id>/`, and a
  `.beads/redirect` or `BEADS_DIR` is followed. A relative path is read from
  the directory you run `bd` in. The source is copied, never moved.
- **The link url is relative.** It reads `.beads/captures/<id>/<name>` when the
  beads directory is named `.beads` (or `_beads`), and `captures/<id>/<name>`
  otherwise: the path is relative to the directory a viewer such as `bv`
  resolves captures against, and never an absolute path, so it is safe to sync.
- **Running it again is safe.** The same file with a new `--note` updates the
  note and copies nothing. A different file with the same name in
  `captures/<id>/` is refused, so the earlier note keeps describing the earlier
  image; `--force` replaces it. Rename the source to keep both.
- **Output.** The text output ends with `stored <path>` (or `already stored
  <path>`); `--json` adds a `file` object with the absolute `path` and
  `copied`.

`captures/` is local to the checkout that holds the tracker. The files are not
part of the Dolt database, so they do not sync to other clones, which see only
the link.

## Handoff comments

A kinded comment carries structured output from one agent to the next: a
plan, review findings, a test report.

```bash
bd comments add bd-a1b2 --kind handoff --author planner --json-file plan.json
echo '{"findings":[]}' | bd comments add bd-a1b2 --kind review --author reviewer --json-file -
bd comments bd-a1b2 --kind handoff --json          # every handoff, data parsed
bd comments bd-a1b2 --kind handoff --last --json   # the latest one only
```

The kind is the first line of the stored comment (`bd-kind: handoff`), so
kinded comments export, import and sync like any comment.

The `tokens` kind is how agent token cost is recorded on a bead: a Claude Code
hook posts one per subagent stop, and `bd comments bd-a1b2 --tokens` adds them up
per role, for the bead and its descendants. See
[Subagent token cost](/integrations/claude-code#subagent-token-cost).

## Waiting on the user

Beads that need a human decision should stay out of agents' queues and show
up together for the human.

```bash
bd label add bd-c3d4 needs-decision
bd list --awaiting-user                                   # ready ones first, waiting ones last
bd config set ready.exclude_labels "needs-decision,needs-design"
bd ready                                                  # never shows them now
```

`awaiting_user.labels` sets which labels count (default `needs-decision`,
`needs-spec`, `needs-design`, `needs-playtest`). Beads with a mock, artifact or
capture link sort first, because they are ready to judge, and beads recorded as
waiting (see below) sort last.

## Questions waiting on an artifact

A question bead says what the user must do to answer it by its label:

| Label | The user answers by |
|---|---|
| `needs-decision` | reading the bead: the options are in its text |
| `needs-spec` | defining the feature first (for example, deciding the trinket collection before trinkets are built); answerable from the text, no artifact needed |
| `needs-design` | looking at something: a mock, an artifact, a capture |
| `needs-playtest` | playing the game: a build |

Often the thing to look at or play does not exist yet when the agent files the
question. Record what the question waits on, so a viewer such as `bv` can keep
it out of the user's ready list until then:

```bash
bd create --title "Pick the slider style" --type task --label needs-design
bd update bd-c3d4 --wait-on mock --wait-note "HTML slider mock from fx-coder"
# later, when the mock exists:
bd link add bd-c3d4 --kind mock --url https://example.com/slider.html
# bd link add: no longer waiting on mock
```

`--wait-on` takes a link kind (`link.kinds`: `mock`, `artifact`, `capture`,
`build` by default, so the kind always names something `bd link add` can
attach). It writes the metadata `wait` (the kind), `wait_at` (RFC3339 UTC) and
`wait_by` (the actor), plus `wait_note` when `--wait-note` is given. A new
`--wait-on` without a note drops the previous note.

`bd link add <id> --kind K` clears the wait in the same write when the bead
waits on `K`: it unsets all four keys and says `no longer waiting on K`
(`--json` adds `"wait_cleared": true`). A link of another kind leaves the wait
alone. A URL pasted in a comment does not clear it; only `bd link add` does.
`bd update <id> --clear-wait` removes the wait by hand. `--clear-wait` cannot
be combined with `--wait-on` or `--wait-note`, and `--wait-note` needs
`--wait-on`.

A question with no `wait` key is ready to answer, so existing beads keep
working. `bd show <id> --context` shows `waiting on: K (note) since <time>` (and
a `wait` object with `--json`) and leaves the four keys out of its metadata
section. `bd prime` teaches agents these conventions, using the labels and link
kinds from config.

## Answers: choices or free text

A question bead says how it is answered, so a viewer such as `bv` shows the
right buttons without guessing the options from the description:

```bash
bd create --title "Mask or no mask?" --type task --label needs-decision \
  --choice "Keep the mask" --choice "Drop it" --recommended a
bd create --title "Which name for the boss?" --type task --label needs-decision --free-text
bd update bd-c3d4 --choice "Keep" --choice "Drop"    # replaces the whole list
bd update bd-c3d4 --clear-choices                    # drops choices and free text
```

`--choice` is repeatable (2 to 8, in the order shown). bd gives them the keys
`a`, `b`, `c`... itself. `--recommended` takes a letter or a 1-based number and
must come with `--choice` in the same command, because the choices are replaced
as a whole. `--free-text` says the answer is prose: the viewer shows a text box
and no buttons. It cannot be combined with `--choice`, and writing one drops the
other. `bd update` refuses `--metadata` next to these flags.

They are stored in two metadata keys, so they export, import and sync like any
metadata: `choices`, an array of `{"key", "text", "recommended"}`, and
`free_text`, `true`. `bd show` prints a `CHOICES:` block (or `ANSWER: free
text`), `bd show --context` carries `choices` and `free_text` fields, and
`bd show --json` has both keys under `metadata`.

A bead that carries a `choices.labels` label (default `needs-decision`) but has
neither draws a warning at `bd create` and `bd update`, and `bd lint` lists it.
Set `choices.on-missing` to `error` to refuse it, or to `none` to stay quiet.
`bd update` runs the check only when the command adds or sets labels or touches
the choices. A command that leaves the choices alone is judged only on the
labels it brings in, so an older question that already carries the label is
never refused for an unrelated edit. The
check covers the flag paths of `bd create` and `bd update`, not `--file`,
`--graph` or the form. A bead filed before these flags keeps working: `bv` falls
back to reading the options from its description.

## Spotting an abandoned claim

`bd update --claim` takes a lease that `bd heartbeat` keeps alive. When a
session is known (`--session` or `CLAUDE_SESSION_ID`), the claim also records
`claim.session` and `claim.at` in metadata. Against a `bd serve` that does not advertise `issues.update.claim` (an older server) the claim is still made, without those two keys, and a one-line notice on stderr says so.

```bash
bd list --stale-claims 30m     # lease expired over 30m ago, or no lease and quiet for 30m
bd reclaim --older-than 30m    # hand those back to the ready queue
```

A claim can also go quiet while its lease is still alive, for example a lead that
ended its turn waiting for a notification that never came. `bd stale --idle`
lists in-progress issues with no activity for a given time, counting the last
update, the lease heartbeat and the last comment, stalest first:

```bash
bd stale --idle 45m            # in-progress issues silent for 45 minutes
bd stale --idle 3h --json      # rows add stage, claim_session, last_activity, idle, idle_seconds
```

`--idle` takes a Go duration and is an alternative to `--days` (giving both is an
error). It defaults to `--status in_progress`. `bd stale --days` is unchanged and
still ignores comments. What to do about a stalled claim is up to the caller:
`bd` only reports it.
