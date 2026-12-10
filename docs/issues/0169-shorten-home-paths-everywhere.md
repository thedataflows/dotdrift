---
type: Issue
title: "0169: display ~ instead of full home path across CLI and TUI"
description: Replace the current user's home directory prefix with ~ across all human-facing path output in status, plan, diff, restore, generate, init, and the TUI.
tags: [issue, ux, status, plan, tui]
timestamp: 2026-12-10T00:00:00Z
---

# ISSUE 0169: Display ~ instead of full home path across CLI and TUI

- **Type**: feature
- **Status**: done
- **Priority**: medium
- **Labels**: [ux, status, plan, tui]
- **Assignee**: lead
- **Related**: [0168](0168-status-unmanaged-confd-full-path.md)
- **Related code**: [`internal/executil/executil.go`](../../internal/executil/executil.go), [`internal/drift/drift.go`](../../internal/drift/drift.go), [`internal/drift/confd.go`](../../internal/drift/confd.go), [`internal/service/render.go`](../../internal/service/render.go), [`internal/service/writes.go`](../../internal/service/writes.go), [`internal/generate/shared.go`](../../internal/generate/shared.go), [`internal/mise/step.go`](../../internal/mise/step.go), [`internal/tui/`](../../internal/tui/), [`cmd/`](../../cmd/)
- **Closing commits**: none

## Summary

Issue 0168 shortened unmanaged `mise` `conf.d` paths under the current
user's home directory to `~/...`. Apply the same rule everywhere
dotdrift prints paths to the user: `status` (header, dotfiles, mounts,
tools, verbose progress), `plan`, `--diff` headers, `restore`,
`generate`, `init`, overwrite prompts, and the TUI (header bar, Profile,
Status, Plan, Restore dialog, and file picker).

## Details

1. Add shared helpers `executil.ShortenHome(path string) string` and
   `executil.ShortenHomeWith(path, home string) string` in
   `internal/executil/executil.go`:
   - Shorten only absolute paths equal to `home` (`~`) or inside `home`
     (`~/...`) with a strict path-segment boundary so sibling paths like
     `/home/user2/...` do not match `/home/user`.
   - Preserve trailing slashes on shortened paths, and pass relative
     paths, non-path labels, and paths outside `home` through unchanged.
2. Replace `formatConfDPath` in `internal/drift/confd.go` with
   `executil.ShortenHomeWith`.
3. In `internal/drift/drift.go`, shorten dotfile targets, symlink-each
   children, stale-child paths, `points to <target>` details, edit
   targets, mount destinations, and verbose probe item labels against
   `pr.HomeDir`.
4. In `internal/service/render.go`, shorten `profile:` and `state:` in
   `RenderStatusHeader`, dotfile/mount/smb paths in `RenderPlanReport`,
   and target/source labels in `RenderDiff` (keeping real paths for
   external diff tool execution).
5. In `internal/service/writes.go`, `cmd/restore.go`,
   `internal/generate/shared.go`, `internal/mise/step.go`, and
   `cmd/init.go`, shorten displayed home paths while keeping real paths
   for filesystem and subprocess operations.
6. In `internal/tui/`, shorten the header profile root, Profile view
   `profile:`/`state:` rows, Status finding/detail items (keeping diff
   matching and jump-to-owner working across both expanded and `~/`
   forms), Restore dialog labels, and file picker `cwd` display.

## Acceptance Criteria

- [x] `executil.ShortenHome` and `executil.ShortenHomeWith` shorten
  `home` to `~`, children to `~/...`, keep sibling prefixes absolute,
  and leave relative/non-path inputs unchanged.
- [x] `drift.Check` and `drift.CheckConfD` emit `~/...` for paths under
  home and absolute paths outside home.
- [x] `RenderStatusHeader`, `RenderPlanReport`, and `RenderDiff` show
  `~/...` for paths under home while external diff still receives real
  filesystem paths.
- [x] `Restore`, `PrintSummary`, `OverwriteTargets`, `init`, and TUI
  views (header, Profile, Status, Plan, Restore dialog, file picker)
  show `~/...` for paths under home.
- [x] Full `go test -mod=readonly -count=1 ./...` passes regardless of
  the test runner's `HOME` value, and `go vet -mod=vendor ./...` exits 0.

## Out of Scope

- Changing machine-consumed paths (`mise.toml`, `plan --json`,
  `state.json`, `InputHash`, filesystem symlinks, subprocess argv).
