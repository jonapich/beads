---
title: Glossary
description: Keep project terms and their definitions in the tracker, so tools and agents read the same words the same way.
---

Every project grows its own vocabulary: "lifeline", "unit of work", "ADR".
The **glossary** keeps those terms, each with a short Markdown definition, in
the tracker itself, where `bd glossary list --json` hands them to any tool that
wants to explain them.

<Note>
The glossary is in this fork's default branch, not in an upstream release. See
[Fork Status](/reference/fork-status).
</Note>

## Add and change terms

```bash
bd glossary set Lifeline "The lease that keeps a claim alive"
bd glossary set "Unit of work" "One transaction that commits atomically"
printf 'First line\n\nMore detail, in **Markdown**.' | bd glossary set ADR -
```

A definition of `-` reads stdin, which is how to enter several lines.

Enter terms in the singular. Tools that highlight terms in text match plurals
of the last word on their own ("lifelines", "dependencies").

A term is trimmed and its inner whitespace is collapsed to one space. It holds
at most 64 characters, at least one letter or digit, and no control characters
(newline and tab included). A definition is trimmed, cannot be empty, and holds
at most 4000 bytes.

## Terms are unique ignoring case

`set` on a term that exists under another spelling replaces it and stores the
new spelling, so one entry remains:

```bash
bd glossary set Lifeline "The lease that keeps a claim alive"
bd glossary set lifeline "The lease that keeps a claim alive"   # now stored as "lifeline"
```

`get` and `remove` ignore case too.

## Read and remove

```bash
bd glossary get lifeline          # the definition
bd glossary list                  # one "term — first line" per line, 80 columns
bd glossary list --json           # [{"term": "...", "definition": "..."}]
bd glossary remove Lifeline       # aliases: rm, delete
```

- `list` sorts by term, ignoring case. `--json` is always an array, `[]` when
  the glossary is empty.
- `get` on a missing term prints `<term> (not in glossary)` to stderr and
  exits 1. With `--json` it prints `{"term", "definition", "found": false}`
  first.
- `remove` on a missing term exits 1 with `no glossary term "<term>"`.

## Where the terms live

Each term is one row in the synced config table, under the key
`kv.glossary.<term>`, with the definition as the value. The glossary is
Dolt-versioned and travels with `bd dolt push` and `bd dolt pull`, like
[memories](/cli-reference/remember). It is not part of `bd export` or
`issues.jsonl`.

`bd kv set glossary.x ...` is refused: the `glossary.` namespace belongs to
`bd glossary`, which validates terms and keeps them unique ignoring case.

Two clones that edit the same term can conflict like any config row. Resolve
it the way you resolve other config conflicts.

For the full list of options, see the [`bd glossary` reference](/cli-reference/glossary).
