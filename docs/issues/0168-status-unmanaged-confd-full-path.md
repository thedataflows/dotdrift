---
type: Issue
title: "0168: status reports full or home-relative paths for unmanaged conf.d files"
description: Unmanaged mise conf.d findings in status must show ~/.config/mise/conf.d/<file> when inside the current user's home directory, or the full absolute path otherwise.
tags: [issue, bug, status, mise, tools]
timestamp: 2026-12-10T00:00:00Z
---

# ISSUE 0168: Status reports full or home-relative paths for unmanaged conf.d files

- **Type**: bug
- **Status**: done
- **Priority**: medium
- **Labels**: [status, mise, tools]
- **Assignee**: lead
- **Related**: [0139](0139-status-unmanaged-confd.md), [0167](0167-filtered-status-confd-unmanaged.md)
- **Related code**: [`internal/drift/confd.go`](../../internal/drift/confd.go), [`internal/drift/confd_test.go`](../../internal/drift/confd_test.go), [`internal/service/reads_test.go`](../../internal/service/reads_test.go)
- **Closing commits**: none

## Summary

`dotdrift status` prints unmanaged `mise` conf.d files with a short
`conf.d/<name>` label (for example `conf.d/agy.toml`). The path must
show where the file lives: `~/...` when the file is under the current
user's home directory (such as `~/.config/mise/conf.d/agy.toml`), or
the full absolute path when it is outside the current user's home
directory.

## Details

`drift.CheckConfD` currently sets `Finding.Item` to `"conf.d/" + e.Name()`.
When a user sees `conf.d/agy.toml - not written by dotdrift (unmanaged)`
or a stale snippet with delete advice, the output does not tell them
which directory holds the file.

Fix:

- In `internal/drift/confd.go`, format `filepath.Join(dir, e.Name())` as
  an absolute path, then replace a leading `<home>/` prefix (from
  `os.UserHomeDir()`) with `~/`. Keep a strict path-segment boundary so
  sibling paths like `/home/user2/...` do not match `/home/user`.
- When the file is not under the current user's home directory (for
  example a custom `XDG_CONFIG_HOME` outside `$HOME`), keep the full
  absolute path.

## Acceptance Criteria

- [x] An unmanaged file under the current user's home directory is
  reported as `~/...` (for example `~/.config/mise/conf.d/agy.toml`).
- [x] An unmanaged file outside the current user's home directory is
  reported with its full absolute path.
- [x] A sibling directory sharing the home path string prefix (for
  example `/tmp/home2/...` when `HOME=/tmp/home`) is not shortened to
  `~/...`.
- [x] `ReadsArea.Status` reports unmanaged `conf.d` files with the
  home-relative or absolute path.
- [x] Full `go test -mod=readonly ./...` and `go vet -mod=vendor ./...`
  pass.

## Out of Scope

- Changing which `conf.d` files are treated as managed or unmanaged.
- Changing how other sections format their finding items.
