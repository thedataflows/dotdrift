---
type: Issue
title: "0170: match exact package names instead of Provides in pacman queries"
description: Require pacman -Q output to match the queried package name so Provides replacements do not trigger false positives in status, when.packages, or the paru mise plugin.
tags: [issue, packages, status, arch]
timestamp: 2026-12-10T00:00:00Z
---

# ISSUE 0170: Match exact package names instead of Provides in pacman queries

- **Type**: bug
- **Status**: done
- **Priority**: medium
- **Labels**: [packages, status, arch]
- **Assignee**: lead
- **Related**: [0003](0003-paru-mise-package-plugin.md)
- **Related code**: [`internal/packages/packages.go`](../../internal/packages/packages.go), [`internal/packages/packages_test.go`](../../internal/packages/packages_test.go), [`internal/paru/paru.go`](../../internal/paru/paru.go), [`internal/paru/paru_test.go`](../../internal/paru/paru_test.go)
- **Closing commits**: none

## Summary

`pacman -Q <name>` falls back to matching `Provides` entries when no
installed package has that exact name. For example, with `ntfsprogs-plus`
installed (`Provides: ntfs-3g`), `pacman -Q ntfs-3g` exits 0 and prints
`ntfsprogs-plus 1.0.0-4`. Because `Paru.IsInstalled` discarded stdout and
checked only the exit status, `dotdrift status` reported an absent
`ntfs-3g` declaration as `still installed`.

## Details

1. In `internal/packages/packages.go` (`Paru.IsInstalled`), capture
   `pacman -Q <name>` stdout and return `true` only when the first
   whitespace-separated field equals the queried bare package name.
2. In `internal/paru/paru.go` (`PackageStatus`), apply the same exact
   package-name check so `dotdrift paru installed` (used by `mise` during
   `apply`) agrees with `status` and `when.packages` (`pacman -Qq`).

## Acceptance Criteria

- [x] `Paru.IsInstalled` returns `false, nil` when `pacman -Q <name>`
  exits 0 with a different package name from `Provides` (for example,
  `ntfsprogs-plus 1.0.0-4` for `ntfs-3g`) or empty output.
- [x] `Paru.IsInstalled` still returns `true, nil` for exact package
  matches, including `aur/` and `manager:` prefixed specs.
- [x] `paru.PackageStatus` marks `Provides`-only matches as missing.
- [x] Full `go test -mod=readonly -count=1 ./...` and
  `go vet -mod=vendor ./...` pass.

## Out of Scope

- Changing `apt` (`dpkg -l`) or `dnf` (`rpm -q`) probes, which already
  match package names rather than virtual provides.
