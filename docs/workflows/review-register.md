---
title: Review register
description: Record review findings and the lead's triage decisions as structured comments, and read what is open, fixed or dropped, round by round.
---

A review that runs in rounds needs memory. Round 1 raises five findings, the
lead fixes three and drops two, round 2 checks the fixes. If all of that is
prose, the next reviewer re-raises what the lead already dropped, and nobody
can answer "is anything still blocking?" without reading every comment. The
**review register** keeps each finding under a stable id with a severity, keeps
the lead's decision next to it, and folds the whole thread into a list you can
ask for.

<Note>
The review register is in this fork's default branch, not in an upstream
release. See [Fork Status](/reference/fork-status).
</Note>

## Record findings and decisions

Findings and decisions are [kinded comments](/multi-agent/agent-memory#handoff-comments)
whose body is a JSON object. Nothing new is stored: the register is read from
the comments, so two reviewers can post to the same bead at once, and every
comment stays as the history of the findings it names.

```bash
bd comments add bd-a1b2 --kind review --author advisor --json-file review.json
bd comments add bd-a1b2 --kind triage --author lead --json-file triage.json
echo '{"round":2,"confirmed":["R1-1"]}' | bd comments add bd-a1b2 --kind review --json-file -
```

| Kind | Who posts it | The body is |
|---|---|---|
| `review` | the reviewer | a record with `findings`, `confirmed` and `still_open` |
| `code-review` | a second reviewer, such as Claude's `/code-review` | the same record as `review` |
| `triage` | the lead, after each round | a record with `decisions` |

### Review record

```json
{
  "round": 2,
  "verdict": "CHANGES",
  "findings": [
    {"id": "R2-1", "severity": "should-fix", "file": "cmd/bd/x.go", "line": 42,
     "summary": "the reader is never closed", "fix": "defer rd.Close()"}
  ],
  "confirmed": ["R1-3"],
  "still_open": ["R1-4", {"id": "R1-5", "summary": "the fix only covers one path"}]
}
```

It is a register record when it holds at least one of `findings`, `confirmed`
and `still_open`. `findings` raises new findings, `confirmed` says a finding is
fixed, and `still_open` says it is not (each entry is an id, or an object with
an `id` and a `summary` of what is still wrong). `round` and `verdict` are
optional, and any other field is allowed and kept in the comment.

| Finding field | Rule |
|---|---|
| `id` | Required. A letter prefix and a number: `R1-3` (round 1, finding 3), `C4`, `A2-1`. Unique within the record. |
| `severity` | Required: `blocking`, `should-fix` or `nit`. |
| `summary` | Required, not empty. |
| `file` | Optional string. |
| `line` | Optional whole number from 1 to 2147483647. A string of digits (`"42"`) is accepted and read as the number. A line outside that range shows no line. |
| `fix` | Optional: what the reviewer suggests. |

### Triage record

```json
{"round": 1, "decisions": [
  {"id": "R1-3", "decision": "fix",  "reason": "real race"},
  {"id": "R1-5", "decision": "drop", "reason": "style only"},
  {"id": "R1-6", "decision": "fixed"}
]}
```

It is a register record when it holds `decisions`. `decision` is `fix` (the
lead will fix it), `drop` (it stays dropped, and a re-review does not raise it
again) or `fixed` (the lead fixed it without a re-review, as with last-round
nits). A `drop` needs a non-empty `reason`.

### Validation

`bd comments add` and `bd comment` check a record before storing it, and refuse
a bad one with an error that names the finding:

```text
invalid review record: finding R1-3: severity "major" (want blocking, should-fix or nit)
```

A `round` that is present must be a whole number >= 1, and an array field must
be an array (`null` counts as absent).

Two more things are refused, because the register could not use them:

- **A body that is not a register record.** The kinds `review`, `code-review`
  and `triage` take one JSON object with one of the arrays above. Prose, JSON
  that is not an object, trailing data after the object, and an object without
  those arrays (a bare `{"verdict":"APPROVE"}`; a review with no findings says
  `"findings": []`) are refused, with the line and column where the text stopped
  being JSON:

  ```text
  kind review takes one JSON object (a register record); the body is not JSON: invalid character 'L' looking for beginning of value at line 1, column 1
  ```

- **An id that names no finding raised on the bead.** A `confirmed` or
  `still_open` id of a review, and the id of a triage decision, must be a
  finding that an earlier `review` or `code-review` comment of the same bead
  raised in its `findings` (`R` and `C` ids alike; the same round's review
  counts for its triage). The record's own `findings` do not count for its own
  `confirmed`, and an id seen only in a decision or a confirmation was never
  raised. Every such id is named at once:

  ```text
  invalid triage record: decision R1-9 names no finding raised on bd-a1b2 (raised: R1-1, R1-2)
  ```

  On a bead whose reviews are all prose, the error says so and asks you to post
  the review again as a JSON record first.

Nothing is stored when a record is refused. The same text is checked whether it
comes from a text argument, `-f`, `--json-file`, or a plain comment that starts
with a `bd-kind: review` header line.

The config key `review.register-check` sets what happens: `error` (the default)
refuses, `warn` stores the comment and prints a warning, and `none` stores it
silently, as before the check, for a project that keeps prose reviews. The
field checks of the first paragraph (a bad severity, a bad id shape) hold
whatever this key says, except that under `none` a plain comment that starts
with a `bd-kind:` header line is stored unchecked, as before.

Comments stored before this check keep folding as they did: prose reviews stay
in `unstructured_reviews`, and orphan rows stay orphans.

## Read the register

```bash
bd comments bd-a1b2 --findings          # text
bd comments bd-a1b2 --findings --json   # the same, as JSON
```

```text
bd-a1b2  3 findings · 1 open (1 blocking/should-fix) · 1 fixed · 1 dropped
Round 1
  R1-1  blocking    fixed    cmd/bd/x.go:42  leak
  R1-5  nit         dropped  docs/a.md:3     typo  (drop: style only)
Round 2
  R2-1  should-fix  open     cmd/bd/y.go:10  slow
```

It reads the bead's own comments, not its descendants, and cannot be combined
with `--kind`, `--last` or `--tokens`. An empty register prints zero counts and
empty arrays, and exits 0. The JSON of the register above, with only its first
finding written out:

```json
{
  "issue_id": "bd-a1b2",
  "counts": {"open": 1, "fixed": 1, "dropped": 1},
  "open_blocking": 1,
  "unstructured_reviews": 0,
  "orphans": 0,
  "rounds": [{"round": 1, "open": 0, "fixed": 1, "dropped": 1}, {"round": 2, "open": 1, "fixed": 0, "dropped": 0}],
  "findings": [{
    "id": "R1-1", "round": 1, "severity": "blocking", "file": "cmd/bd/x.go", "line": 42,
    "summary": "leak", "fix": "close it",
    "kind": "review", "author": "advisor", "raised_at": "2026-12-12T10:00:01Z",
    "status": "fixed", "decision": "fix", "reason": "real",
    "decided_by": "lead", "decided_at": "2026-12-12T10:05:00Z",
    "history": [{"at": "2026-12-12T10:00:01Z", "author": "advisor", "kind": "review", "event": "raised"}]
  }]
}
```

`open_blocking` counts the open findings whose severity is `blocking` or
`should-fix`: the number that must reach 0 before the work is committed.
`file`, `line`, `fix`, `decision`, `reason`, `decided_by` and `decided_at` are
left out when there is nothing to say. Each `history` entry has an `event`:
`raised`, `fix`, `drop`, `fixed`, `confirmed` or `still_open`, and a `note`
(the reason of a decision, or the summary of a `still_open`) when there is one.
Findings are sorted by round, then in the order they were first seen.

## How the register is built

The register is a fold over the bead's comments, read in the order the bead
lists them. A tool that wants the same answer (`bv` does) applies these rules:

1. Only comments of kind `review`, `code-review` or `triage` whose body is a
   register record count. Other comments are ignored, except that a `review` or
   `code-review` comment that is not a record is counted in
   `unstructured_reviews`.
2. A finding seen for the first time takes its `round` from the record's
   `round`, else from the digits after the letters of its id (`R2-1` is round 2,
   `C3` names none), else 1. It also takes the `kind`, `author` and `raised_at`
   of that comment, and starts `open`. A later entry with the same id updates
   the severity, file, line, summary and fix it carries (newest wins; a field
   it leaves out is kept), and never the round.
3. A `fix` decision sets the status `open` and records the decision. `drop`
   sets `dropped`. `fixed` sets `fixed`.
4. A later review's `confirmed` sets `fixed`. Its `still_open` sets `open`,
   keeps the decision, and adds the summary it carries to the history.
5. The newest event wins. A decision or confirmation for an id that was never
   raised is kept as an orphan row, with the status the event gives and an empty
   summary and severity, and counts in `orphans`, so data is never lost
   silently. `bd comments add` no longer writes one unless
   `review.register-check` is `warn` or `none`, so orphans come from those
   modes or from comments stored before the check. If the finding is raised
   afterwards, the row takes the round, kind, author and `raised_at` of that
   raise and keeps its status.
6. An entry without an id is skipped, so a record written before validation, or
   by another tool, still folds.

Ids are compared exactly, after trimming surrounding spaces; case matters
(`r1-3` is not `R1-3`).

Ids are unique per bead. Reviewers that post in parallel use distinct prefixes:
`R` for the reviewer, `C` for `/code-review`, and so on.
