---
type: Issue
title: "0167: filtered status reports active modules' conf.d snippets as unmanaged"
description: A module-filtered status run must not list the conf.d snippets of active, filtered-out modules as unmanaged.
tags: [issue, bug, status, mise, tools]
timestamp: 2026-12-10T00:00:00Z
---

# ISSUE 0167: Filtered status reports active modules' conf.d snippets as unmanaged

- **Type**: bug
- **Status**: done
- **Priority**: high
- **Labels**: [status, mise, tools]
- **Assignee**: lead
- **Related**: [0138](0138-confd-sweep-partial-apply.md), [0139](0139-status-unmanaged-confd.md)
- **Related code**: [`internal/service/reads.go`](../../internal/service/reads.go), [`internal/drift/confd.go`](../../internal/drift/confd.go), [`internal/resolve/resolve.go`](../../internal/resolve/resolve.go)
- **Closing commits**: none

## Summary

`dotdrift status <module>` lists the conf.d snippets of active modules
as `unmanaged` when the filter leaves those modules out. The advice
says to delete them. The advice is wrong: the modules are active.

## Details

Example: `dotdrift status --profile ~/dotfiles environment.d`.

`ReadsArea.Status` calls `drift.CheckConfD(pr.Plan, mise.ToolsFragmentDir())`.
`pr.Plan` is the module-filtered plan. It has tools only for the
selected modules. Every other `conf.d/<module>.toml` snippet looks
stale, so status lists it as `unmanaged` with the delete advice
(issue 0139). Apply never deletes in conf.d (issue 0138), but a user who
follows the advice would lose the tools of an active module.

The module filter moves the modules that are not named to
`Profile.Skipped` with `profile.FilterReason`. Those modules are still
active. Other skip reasons (`disabled`, a failed `when`) mean the
module is not active, so a stale snippet of such a module stays
`unmanaged`.

Fix:

1. Add `layerPaths(root string, f *facts.Facts, dir string) (base, host, user string)`
   in `internal/resolve/resolve.go`.
   - It returns `modules/<dir>`, `hosts/<hostname>/modules/<dir>`, and
     `users/<username>/modules/<dir>` under the profile root.
   - It returns an empty string for the host path when `f` or the
     hostname is empty. It returns an empty string for the user path when
     `f` or the username is empty.
   - `Resolve` and `FilteredToolModules` both call it. This gives one
     source for the layer paths.
2. Add `resolve.FilteredToolModules(p *profile.Profile, f *facts.Facts) []string`.
   - Return nothing when `p` is nil or `p.Root` is empty.
   - Read the `p.Skipped` entries with `Reason == profile.FilterReason`.
   - For each entry, use the directory name `filepath.Base(m.Path)` to
     get the layer paths from `layerPaths`.
   - Check each layer file with `loadModuleConfig`. There is no extra
     merge: one layer with at least one tool is enough. The layer files
     are the only source. The representative `Module.Config` is not used.
   - Skip an empty path. Best effort: skip a layer whose `module.toml`
     cannot be read or decoded. Filtered status must not fail because of
     it.
   - Return the module ID of each entry that declares at least one tool.
     The ID can differ from the directory name.
3. Change `drift.CheckConfD` to
   `CheckConfD(plan *resolve.Plan, dir string, extraManaged []string) []Finding`.
   For each `mod` in `extraManaged`, add `filepath.Base(mod) + ".toml"`
   to the managed set.
4. In `ReadsArea.Status`, call
   `drift.CheckConfD(pr.Plan, mise.ToolsFragmentDir(), resolve.FilteredToolModules(pr.Profile, pr.Facts))`.

## Acceptance Criteria

- [x] On a filtered status run, the `conf.d` snippet of an active,
  filtered-out module with `[tools]` in the base layer is not listed as
  `unmanaged`.
- [x] The same holds when the `[tools]` come only from a host or user
  overlay layer.
- [x] A filtered-in module with no tools and a stale snippet is still
  `unmanaged` (`Module` is the module name).
- [x] A filtered-out active module with no tools and a stale snippet is
  still `unmanaged`.
- [x] A disabled module that declares tools, with a stale snippet, is
  still `unmanaged` (a `disabled` skip is not `profile.FilterReason`).
- [x] A snippet of a module that is not in the profile, and a file
  without the generated marker, are still `unmanaged`.
- [x] `drift.CheckConfD(plan, dir, []string{"dev"})` treats `dev.toml` as managed
  and still lists the other unmanaged files.
- [x] `resolve.FilteredToolModules` returns the IDs of the
  `profile.FilterReason` modules that declare tools in the base, host,
  or user layer. It returns nothing for a tool-less module, a
  non-filter skip, or a nil profile.
- [x] The full `go test -mod=readonly ./...` run passes.

## Out of Scope

- Change to the unmanaged rules for unfiltered status runs.
- Change to what apply writes or deletes in `conf.d`.
- Listing managed snippets as checked items.
