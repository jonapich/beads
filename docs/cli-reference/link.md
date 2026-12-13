---
title: "bd link"
description: "Link two issues with a dependency"
---

{/* AUTO-GENERATED: do not edit manually */}

Generated from `bd help --doc link`.

Link two issues with a dependency.

Shorthand for 'bd dep add &lt;id1&gt; &lt;id2&gt;'. By default creates a "blocks"
dependency (id2 blocks id1). Use --type to specify a different relationship.

Examples:
  bd link bd-123 bd-456                    # bd-456 blocks bd-123
  bd link bd-123 bd-456 --type related     # bd-123 related to bd-456
  bd link bd-123 bd-456 --type parent-child

```
bd link <id1> <id2> [flags]
bd link [command]
```

**Flags:**

```
  -t, --type string   Dependency type (blocks|tracks|related|parent-child|discovered-from) (default "blocks")
```

## bd link add

Attach a typed link to an issue.

Links are stored in the issue's metadata as link.&lt;kind&gt; arrays. Allowed kinds
come from config link.kinds (default: mock, artifact, capture, build, commit,
doc). Adding a URL that is already linked under the same kind updates its note.

When the issue waits on this kind (bd update --wait-on &lt;kind&gt;), the same write
ends the wait. When the user sent the issue back for exactly this kind (bd
approval --revise --wait-on &lt;kind&gt;) and it is still waiting, the same write
also puts it back to pending approval in the user's queue, so link the artifact
last.

A commit link can also carry the branch and the git repo the commit lives in.
bd close --commit records them (and bd orphans --unmerged reads them); adding
the same commit again here keeps them.

--file stores a capture: it copies the file into captures/&lt;id&gt;/ under the
tracker's beads directory (the main checkout's, also when run from a linked git
worktree) and links it under kind capture, in one call. Running it again with
the same file only updates the note; a different file with the same name is
refused unless --force replaces it. The link url is relative to the directory
bv serves captures from, never an absolute path.

Examples:
  bd link add bd-123 --kind mock --url https://example.com/mock.png --note "v2, dark theme"
  bd link add bd-123 --kind commit --url abc1234
  bd link add bd-123 --file shot.png --note "A) dark theme"
  bd list --has-link mock

```
bd link add <id> (--url <url> | --file <path>) [--kind <kind>] [--note <text>] [flags]
```

**Flags:**

```
      --file string   Store this file as a capture in the tracker's captures/<id>/ and link it (implies --kind capture)
      --force         With --file: replace a different file of the same name in captures/<id>/
      --kind string   Link kind (config link.kinds; default mock, artifact, capture, build, commit, doc)
      --note string   Short note shown with the link
      --url string    Link target (URL, path, or commit hash)
```

## bd link list

List an issue's typed links

```
bd link list <id> [--kind <kind>] [flags]
```

**Flags:**

```
      --kind string   Only list links of this kind
```

## bd link rm

Remove a typed link from an issue

```
bd link rm <id> --url <url> [--kind <kind>] [flags]
```

**Aliases:** remove

**Flags:**

```
      --kind string   Only remove the link under this kind
      --url string    URL of the link to remove
```
