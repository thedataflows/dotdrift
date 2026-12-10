---
type: Issue
title: "0172: remove unused production helpers and move FakeRunner to misetest"
description: Delete dead production methods (theme.Meta/Mark, ReadsArea.ModuleConfigAt, ConfigArea.Root, Registry.Recommend stack), move mise.FakeRunner out of production code into internal/misetest, and remove untracked scratch tmp/.
tags: [issue, cleanup]
timestamp: 2026-12-10T00:00:00Z
---

# ISSUE 0172: Remove unused production helpers and move FakeRunner to misetest

- **Type**: chore
- **Status**: done
- **Priority**: low
- **Labels**: [cleanup]
- **Assignee**: lead
- **Related**: [0171](0171-remove-dead-packages-present.md)
- **Related code**: [`internal/tui/theme.go`](../../internal/tui/theme.go), [`internal/service/reads.go`](../../internal/service/reads.go), [`internal/service/config.go`](../../internal/service/config.go), [`internal/generate/registry.go`](../../internal/generate/registry.go), [`internal/mise/mise.go`](../../internal/mise/mise.go), [`internal/misetest/fake.go`](../../internal/misetest/fake.go)
- **Closing commits**: none

## Summary

Remove remaining dead production helpers found by whole-repo call-site
and `deadcode` scans, isolate the cross-package test fake `FakeRunner`
into `internal/misetest`, and remove the untracked `tmp/` scratch folder.

## Details

1. Delete unused `(t theme) Meta` and `(t theme) Mark` in
   `internal/tui/theme.go`.
2. Delete unused `(r *ReadsArea) ModuleConfigAt` in
   `internal/service/reads.go` and its test in
   `internal/service/reads_test.go`, plus its now-unused callee
   `profile.LoadModuleConfig` in `internal/profile/profile.go`.
3. Delete unused `(a *ConfigArea) Root` in `internal/service/config.go`.
4. Delete unused `Registry.Recommend`, `evalRecommended`,
   `ErrNoRecommendation`, `Entry.RecommendedIf`, `Entry.familyName`,
   `generate.KernelRelease`, `recommended_if` in `registry.toml`, and
   their unit tests in `internal/generate/registry_test.go`.
5. Move `mise.FakeRunner` from `internal/mise/mise.go` to
   `internal/misetest/fake.go` and update the 10 test files using it.
6. Remove the untracked, gitignored `tmp/` scratch directory.

## Acceptance Criteria

- [x] `deadcode .` reports zero unreachable functions from `main`.
- [x] Full `go test -mod=readonly -count=1 ./...` and
  `go vet -mod=vendor ./...` pass.
