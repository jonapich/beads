---
title: "bd glossary"
description: "Project glossary commands"
---

{/* AUTO-GENERATED: do not edit manually */}

Generated from `bd help --doc glossary`.

Commands for the project glossary: terms with Markdown definitions.

Each term is stored in the synced config table (kv.glossary.&lt;term&gt;), so the
glossary travels with dolt push/pull. Terms are unique case-insensitively.

Enter terms in the singular; plurals match automatically.

Examples:
  bd glossary set Lifeline "The lease that keeps a claim alive"
  bd glossary get lifeline
  bd glossary list --json
  bd glossary remove Lifeline

```
bd glossary [command]
```

## bd glossary get

Print the definition of a glossary term. The lookup is case-insensitive.

A missing term prints "&lt;term&gt; (not in glossary)" to stderr and exits 1.

Examples:
  bd glossary get lifeline
  bd glossary get ADR --json

```
bd glossary get <term> [flags]
```

## bd glossary list

List all glossary terms, sorted case-insensitively.

The human output is one "term — first line of the definition" line per term,
cut at 80 columns. With --json the output is always an array of
&#123;"term", "definition"&#125; objects, [] when the glossary is empty.

Examples:
  bd glossary list
  bd glossary list --json

```
bd glossary list [flags]
```

## bd glossary remove

Remove a glossary term. The lookup is case-insensitive.

A missing term exits 1 with: no glossary term "&lt;term&gt;".

Examples:
  bd glossary remove Lifeline
  bd glossary rm lifeline

```
bd glossary remove <term> [flags]
```

**Aliases:** rm, delete

## bd glossary set

Create or replace a glossary term.

The definition is Markdown. A definition of "-" reads it from stdin, which is
how to enter several lines. Terms are unique case-insensitively: setting
"lifeline" when "Lifeline" exists replaces it and stores the new spelling.

Terms are trimmed, inner whitespace is collapsed, and a term holds at most 64
characters, at least one letter or digit, and no control characters. A
definition holds at most 4000 bytes. Enter terms in the singular; plurals
match automatically.

Examples:
  bd glossary set ADR "Architecture decision record"
  bd glossary set "Unit of work" "One transaction that commits atomically"
  printf 'First line\n\nMore detail' | bd glossary set Lifeline -

```
bd glossary set <term> <definition> [flags]
```
