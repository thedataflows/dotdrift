---
type: Issue
title: "0175: CI golden tests fail when repo checkout lives under HOME"
description: Service and TUI golden tests fail on GitHub Actions runners because ShortenHome rewrites repo-relative profile paths to ~/... before requireGoldenSub and requireGolden substitute $PROFILE.
tags: [issue, bug, ci, tests]
timestamp: 2026-12-11T00:00:00Z
---

# ISSUE 0175: CI golden tests fail when repo checkout lives under HOME

- **Type**: bug
- **Status**: done
- **Priority**: medium
- **Labels**: [ci, tests]
- **Assignee**: lead
- **Related**: [0169](0169-shorten-home-paths-everywhere.md), [0174](0174-ci-lint-ineffassign-and-services-test-race.md)
- **Related code**: [`internal/service/reads_test.go`](../../internal/service/reads_test.go), [`internal/service/render_test.go`](../../internal/service/render_test.go), [`internal/tui/helpers_test.go`](../../internal/tui/helpers_test.go), [`internal/tui/nav_test.go`](../../internal/tui/nav_test.go)
- **Closing commits**: none

## Summary

The GitHub Actions `test` job fails on five golden tests (`TestRender_planReport_golden`, `TestNav_flatModuleList`, `TestNav_expandedModuleShowsOverlayChildren`, `TestNav_dirtyMarkersPerFile`, and `TestNav_failedModuleGreyedOut`) while `act -j test` passes locally.

On GitHub-hosted runners, the checkout path (`/home/runner/work/dotdrift/dotdrift`) sits inside `HOME` (`/home/runner`). Issue 0169 made CLI and TUI renderers pass displayed paths through `executil.ShortenHome`, which rewrites the checked-in `testdata/profiles/...` paths to `~/work/dotdrift/dotdrift/testdata/profiles/...`. The golden helpers (`requireGoldenSub` and `requireGolden`) only replaced the raw absolute path with `$PROFILE`, so the shortened `~/...` path stayed in the output and failed comparison. Local runs and `act` mount the repo outside `HOME`, so `ShortenHome` did not rewrite those paths.

## Details

1. In `requireGoldenSub` (`internal/service/reads_test.go`) and `requireGolden` (`internal/tui/helpers_test.go`), also replace `executil.ShortenHome(from)` with `to` when `ShortenHome(from) != from`.
2. Add `TestRender_planReport_golden_repoUnderHome` (`internal/service/render_test.go`) and `TestNav_flatModuleList_repoUnderHome` (`internal/tui/nav_test.go`) that set `HOME` to the parent of the repository root so local runs and `act` catch regressions.

## Acceptance Criteria

- [x] `HOME=/mnt/linux2/dev go test -mod=vendor -race ./...` passes across all packages.
- [x] `go test -mod=vendor -race ./...` and `go vet -mod=vendor ./...` pass with default `HOME`.
- [x] Regression tests fail before the fix and pass after the fix.

## Out of Scope

- Changes to production `executil.ShortenHome` behavior or `.github/workflows/ci.yml`.
