<!--
Thanks for the pull request. Keep it to one logical change, and use a
conventional-commit title (feat:, fix:, docs:, test:, chore:, ci:, refactor:,
style:) — the release notes are generated from it.
-->

## What

<!-- One or two sentences: what this changes from a user's point of view. -->

## Why

<!--
The problem it solves. Link the issue if there is one (Fixes #123). If this
changes behaviour someone could be relying on, say so explicitly.
-->

## Which package(s)

<!--
List them. One owner per package and frozen contracts between packages, so a
diff that crosses a package boundary needs a reason.
-->

## Tests

<!-- What you added, and how to see it fail without the change. -->

## Checklist

- [ ] Tests added or updated, and they fail without this change
- [ ] `make ci` is green locally (build, vet, `-race`, lint, tidy)
- [ ] Conventional-commit title; breaking changes marked with `!` and explained
- [ ] Docs in `docs/` updated if this makes any of them wrong
- [ ] No new exported API across a package boundary without a reason stated above
- [ ] Event envelope changes are **additive only** — no field removed or repurposed
- [ ] **Sources stay policy-free**: no matching, retry, debounce, exit-code or
      redaction decisions added inside a source
- [ ] No credential reaches argv, a child's environment, stdout, or the
      resumable state file
