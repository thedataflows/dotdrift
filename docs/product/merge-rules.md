---
type: Specification
title: Merge rules
description: Layer precedence for host and user overlays.
tags: [product, merge]
timestamp: 2026-07-14T00:00:00Z
---

# Precedence (low → high)

1. `modules/<id>/` (base)
2. `hosts/<hostname>/`
3. `users/<username>/` — **wins on conflicts**

`<username>` is the OS account name (`os/user.Current()`), never `$USER`.
Under `sudo dotdrift apply` the process account is root, so **root's overlays
are selected**, not the invoking user's. Running unprivileged, a user overlay
owned by a uid-0 account is not selectable; its modules surface as skipped
with reason `requires root (run with sudo)` in the `modules` listing, and
`plan`/`status`/`apply` emit one warning naming the count (issue 0029).

# Rules

| Kind | Resolution |
|------|------------|
| Dotfiles target path | Higher layer wins by default (`user > host > base`); unmentioned lower-layer targets survive. With `defaults = true` on a host or user entry, lower layers apply first (`base -> host -> user`) and the higher layer overrides matching files on top (`symlink-each`, directory `copy`/`template`). `defaults = true` on base is a resolve error; explicit `defaults = false` on base logs a warning (issue 0165) |
| Dotfiles target path across modules | **Error at resolve time** — two selected modules claiming the same target fail naming the target and both modules (would emit a duplicate-key `mise.toml`) |
| Dotfiles edit entry (`<file>/<id>`) | User entry wins **per edit id** on a file; other edit ids on the same file survive (the map key is the full `<file>/<id>`) |
| Edit entry vs whole-file on same file | **Error at resolve time** — mise refuses edits through a managed symlink; fail naming both modules and the file |
| File tree same relative path | Base declarations search `user > host > base` (file-only overlays). Host and user declarations resolve within their own layer (and user over host) and never fall back to base. Missing, broken-symlink, or permission-denied sources fail at resolve time (issue 0165) |
| Packages present/absent | Higher layer wins; absent can cancel present |
| Tools map keys | Higher layer wins |
| Secrets map keys | Higher layer wins per secret name |
| Hooks (`pre`, `post`) | **Appends in order** (`base -> host -> user`); never overridden or deduplicated |
| `modules.disable` | **Union** across layers (any disable sticks; no silent re-enable in v0.1) |
| Module `disabled` property | **Union** across layers — same semantics as `modules.disable` |
| `when` filters | Evaluated on module; fail → not selected |
| Module `scope`, `description` | **Representative layer only** (base preferred by discovery order); overlay declarations are ignored |
| `systemd.units.<name>` | **Whole-entry by name**: higher layer replaces lower layer |
| `services.<name>` | **Whole-entry by name**: higher layer replaces lower layer |
| `mounts.<name>` | **Whole-entry by name**: higher layer's entry fully replaces the lower layer's (like dotfiles per-target); no field-level merge |
| `smb.shares.<name>` | **Whole-entry by name**, same as mounts |
| `smb` scalars (`group`, `users`, `avahi`) | **Replace when set**: a higher layer's non-empty value (or present `avahi` key) replaces; unset keys leave the lower value. `users` replaces wholesale — never appended (contrast: hooks append) |
| `.ignore` files | Gitignore-compatible rules at any directory level (`root -> ... -> subdir`); deeper `.ignore` overrides shallower `.ignore`. Excludes modules from discovery and files from directory deployment, drift, orphans, onboard, and input hashing (issue 0166) |

# Overlay-only modules (ADR-0001)

Presence = managed holds per layer: a module that exists only under
`hosts/<hostname>/modules/<dir>/` or `users/<username>/modules/<dir>/` is
selected like a base module. During merge the absent layers are treated as
empty, so packages, tools, dotfiles, and hooks resolve from whichever layers
exist. Layer directories key on the module **directory name**, never the
declared `id`: the user overlay for `hosts/<h>/modules/foo/` lives at
`users/<u>/modules/foo/` regardless of the `id` in its `module.toml`.

The representative module config (the first layer in base → host → user
order containing the directory) supplies module-level metadata such as
`scope`, `id`, `description`, and `when`; overlays merge only packages, tools,
dotfiles, hooks, mounts, and smb.

`when` filter values match detected facts by **case-sensitive exact match**
(`when.distro: Arch` never matches detected `arch`). GPU detection is
**first-match** over `lspci` output (nvidia → amd → intel), and `when.gpu` is
a **single string**, not a list. `when.packages`/`when.tools` match against
installed status probed lazily at load (packages via the detected package
backend, tools via `mise current`; see [profile layout](profile-layout.md)
for the probe and fail-open contract). `[when]` is a boolean expression:
leaves AND by default, with `or`/`and`/`not` combinators nesting
arbitrarily (see [profile layout](profile-layout.md) for the grammar).

# Plan visibility

`dotdrift plan` and `dotdrift modules` SHOULD show winning layer for overridden targets.
