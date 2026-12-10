---
type: Issue
title: "0170: match exact package names instead of Provides in pacman queries"
description: Match exact package names in pacman IsInstalled so absent packages do not false-positive on Provides, while present packages satisfied via Provides emit a non-drift warning naming the actual package.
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
- **Related code**: [`internal/packages/packages.go`](../../internal/packages/packages.go), [`internal/packages/packages_test.go`](../../internal/packages/packages_test.go), [`internal/drift/drift.go`](../../internal/drift/drift.go), [`internal/drift/drift_test.go`](../../internal/drift/drift_test.go), [`internal/service/probes.go`](../../internal/service/probes.go), [`internal/tui/statusview.go`](../../internal/tui/statusview.go), [`internal/paru/paru.go`](../../internal/paru/paru.go)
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
2. Add optional `packages.ProviderChecker` (`ProvidedBy`) on `Paru` and
   wire it into `drift.Probes.ProvidedBy` in `internal/service/probes.go`.
3. Add non-drift `drift.Warn` status (`(warn)` suffix, warn/amber hue in
   CLI and TUI, counted as a passed check, never as drift). When a
   `present` package is not installed by exact name, `checkPackages` checks
   `ProvidedBy` and emits `Warn` with `provided by <actual>` instead of
   `Drift (missing)`. `absent` packages check `IsInstalled` only.
4. Keep `paru.PackageStatus` accepting `Provides` hits for `present`
   packages (rejecting only empty output) so `apply` does not try to
   overwrite an installed provider.

## Acceptance Criteria

- [x] `Paru.IsInstalled` returns `false, nil` when `pacman -Q <name>`
  exits 0 with a different package name from `Provides` (for example,
  `ntfsprogs-plus 1.0.0-4` for `ntfs-3g`) or empty output.
- [x] `Paru.IsInstalled` still returns `true, nil` for exact package
  matches, including `aur/` and `manager:` prefixed specs.
- [x] `drift.Check` emits `Warn` (`provided by <actual>`) for `present`
  packages satisfied via `Provides`, and `OK` for `absent` packages
  matched only via `Provides`.
- [x] CLI and TUI render `Warn` findings with `(warn)` in warn/amber
  hue without counting them as drift.
- [x] `paru.PackageStatus` treats `Provides` hits as satisfied so
  `apply` does not conflict with the provider.
- [x] Full `go test -mod=readonly -count=1 ./...` and
  `go vet -mod=vendor ./...` pass.

## Out of Scope

- Changing `apt` (`dpkg -l`) or `dnf` (`rpm -q`) probes, which already
  match package names rather than virtual provides.
