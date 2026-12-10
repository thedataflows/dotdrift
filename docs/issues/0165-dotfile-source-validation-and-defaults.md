---
type: Issue
title: Dotfile source validation and defaults layering
description: Stop with error on missing, unresolvable, or denied dotfile sources, and add optional defaults = false layering for host and user modules.
tags: [issue, dotfiles, resolve, profile]
timestamp: 2026-12-10T00:00:00Z
---

# ISSUE 0165: Dotfile source validation and defaults layering

- **Type**: feature
- **Status**: done
- **Priority**: high
- **Labels**: [dotfiles, resolve, profile]
- **Assignee**: lead
- **Related**: [contract invariant 8](../product/contract.md), [issue 0153](0153-absolute-dotfile-source-paths.md)
- **Related code**: [`internal/profile/`](../../internal/profile/), [`internal/resolve/`](../../internal/resolve/)
- **Closing commits**: bee9f29

## Summary

A `[dotfiles]` entry whose `source` points to a missing, unresolvable, or permission-denied path must fail at resolve time instead of falling back or passing silently. Add an optional `defaults = false` boolean key on `[dotfiles]` entries so host and user modules can apply lower-layer dotfiles first and layer their own files on top.

## Details

Three source-validation gaps exist in `internal/resolve/resolve.go`:

1. `resolveSource` searches `user -> host -> base` regardless of which layer declared the entry and discards non-ENOENT `os.Stat` errors, so a missing, broken-symlink, or permission-denied source in a host/user layer silently falls back to `base`.
2. `filepath.Join` collapses `..` segments that exit and re-enter the same module directory (for example `../../modules/<id>/...` from `hosts/<h>/modules/<id>`), bypassing the escape check.
3. Absolute sources skip existence and access checks at resolve time; only an absolute source produced by another dotfile entry target in the same plan (chained entries, issue 0158) may be absent before apply. Whole-file entries with an empty `source` also pass resolve.

For directory-level host/user overrides (such as `environment.d`), overriding a target in a host or user `module.toml` currently replaces the base directory wholesale. Adding `defaults = false` (`*bool` on `profile.Dotfile`) lets host/user entries opt into `defaults = true`, applying lower layers first (`base -> host -> user`) and overlaying the higher layer on matching relative paths. Setting `defaults = true` on a base module is a resolve error; explicitly setting `defaults = false` on a base module logs a warning.

## Acceptance Criteria

- [x] A whole-file `[dotfiles]` entry with empty `source` fails at resolve time.
- [x] A relative `source` with `..` escaping above the module directory fails even if later segments re-enter it.
- [x] A relative `source` declared in a `host` or `user` layer that is missing in that layer fails instead of falling back to `base`.
- [x] A broken symlink or permission-denied `source` fails at resolve time and never falls back to a lower layer.
- [x] A missing, unresolvable, or denied absolute `source` fails at resolve time unless another dotfile entry in the plan targets that path (or a parent directory of it).
- [x] `[dotfiles]` entries accept optional `defaults = true|false` (default `false`) and round-trip through `EncodeDotfilesSection`.
- [x] `defaults = true` in a base module is a resolve error; explicit `defaults = false` in a base module logs a `zerolog` warning.
- [x] `defaults = true` in a host or user module applies lower-layer dotfiles first then the current layer on top (`symlink-each` and directory `copy`), preserving base-only files and overriding matching files.
- [x] Docs updated: `docs/product/contract.md`, `docs/product/profile-layout.md`, `docs/issues/index.md`, `docs/log.md`.

## Out of Scope

- Normalizing trailing slashes on `[dotfiles]` target keys (trailing slash distinguishes directory targets).
- `.ignore` file handling (tracked in issue 0166).
