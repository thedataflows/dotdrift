---
type: Issue
title: Support gitignore-compatible .ignore files at any level
description: Read .ignore files at any directory level using gitignore syntax and apply exclusions across discovery, dotfiles, drift, orphans, onboard, and input hashing.
tags: [issue, ignore, dotfiles, profile, drift]
timestamp: 2026-12-10T00:00:00Z
---

# ISSUE 0166: Support gitignore-compatible .ignore files at any level

- **Type**: feature
- **Status**: done
- **Priority**: high
- **Labels**: [ignore, dotfiles, profile, drift]
- **Assignee**: lead
- **Related**: [issue 0165](0165-dotfile-source-validation-and-defaults.md), [profile layout](../product/profile-layout.md)
- **Related code**: [`internal/ignore/`](../../internal/ignore/), [`internal/profile/`](../../internal/profile/), [`internal/resolve/`](../../internal/resolve/), [`internal/mise/`](../../internal/mise/), [`internal/drift/`](../../internal/drift/), [`internal/onboard/`](../../internal/onboard/)
- **Closing commits**: fe2cc13

## Summary

Dotdrift must read `.ignore` files at any directory level in a profile and apply their contents using gitignore-compatible matching rules.

## Details

Profiles often hold disabled drop-ins (for example `*.disabled`), scratch notes, or disabled module directories that should not be deployed, discovered, flagged as orphans, or adopted by onboard. A single shared `internal/ignore` matcher evaluates `.ignore` files from the profile root down to any target path with gitignore semantics: blank lines, `#` comments, trailing space stripping, `!` negation (never re-including inside an excluded parent directory), trailing `/` directory-only patterns, leading/interior `/` anchoring, `*`, `?`, `[...]` character classes, and `**` wildcards. Deeper `.ignore` files override shallower ones. `.ignore` files themselves are never deployed as dotfiles, flagged as orphans, or adopted.

## Acceptance Criteria

- [x] `internal/ignore` matches gitignore syntax (comments, blank lines, negation, dir-only trailing `/`, anchoring, `*`, `?`, `[...]`, `**`, cascading nested `.ignore` files).
- [x] Module discovery skips directories ignored by `.ignore`.
- [x] Directory dotfile entries (`symlink-each`, `copy`) collect `.ignore` exclusions into `DotfileEntry.Exclude` and emit `exclude = [...]` in generated `mise.toml`; `.ignore` files themselves are excluded.
- [x] `defaults = true` directory merges skip `.ignore` files and ignored paths.
- [x] `ResolveBootstrapFiles`, `checkCopyDir`, `CheckOrphans`, `onboard` orphan adoption, and `InputHash` skip `.ignore` files and ignored paths.
- [x] End-to-end test with real `mise` confirms `defaults = true` + `.ignore` deploys only non-ignored files from base and host.
- [x] Docs updated: `docs/product/profile-layout.md`, `docs/product/contract.md`, `docs/issues/index.md`, `docs/log.md`.

## Out of Scope

- Reading `.gitignore` or global git excludes (dotdrift reads `.ignore` files only).
