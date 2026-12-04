# Checking Markdown conflict resolution

The existing `-kind entries` and `-kind plans` modes retain their strict diff3
contracts. A nonempty conflicting historical base still requires a decision.

`-kind main-additions` is a separate, narrower current-parent check:

```sh
go run ./tools/mergecheck -kind main-additions -base old.md -ours source.md -theirs main.md -result CHANGELOG.md
```

It requires the result to equal the **complete source file byte for byte**, a
nonempty current main, at least one addition, and every current main line
(including blank and repeated lines and final newline) preserved in order.
Consequently only insertions relative to the whole current main are accepted.
Deletion, replacement, reordering, dropped occurrences and edits to the result
fail. The historical base is read and validated but does not define this mode's
predicate: both current parents may already have replaced old placeholder text.
This structural proof does not decide whether newly added statements are true.

`-resolve` can write that exact source only into a file containing a complete
unresolved conflict. It refuses an already resolved file and leaves rejected
inputs untouched. This mode does not grant permission to change a branch, widen
the canonical MERGE allowlist, bypass OWNER or skip independent REVIEW/CI8.

For the root `CHANGELOG.md`, `-kind changelog-placeholder` handles two branches
that independently replaced the placeholder under `## Не выпущено`. The base
section must contain exactly `Изменения после vX.Y.Z будут перечисляться здесь.`
for the immediately following dated version heading. The PR must replace only
that sentence with one list entry. The same section in current main must
contain one or more list entries. A second copy of the PR entry, a different
following release heading, or conflict markers in a parent cause rejection.

The canonical result inserts the entire PR entry after the last main entry,
with a blank line between them. It retains every other byte of current main,
including independent edits to older release notes. Use the same four file
flags with `-resolve` to write into an unresolved file, then run the same
command without `-resolve` to verify the complete result.
