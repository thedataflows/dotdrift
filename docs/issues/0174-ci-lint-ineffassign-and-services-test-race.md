---
type: Issue
title: "0174: CI lint ineffassign and drift services test data race"
description: CI lint fails on an ineffectual assignment in internal/drift/confd.go, and CI test fails under -race on an unsynchronized slice append in internal/drift/services_test.go.
tags: [issue, bug, ci, drift]
timestamp: 2026-12-11T00:00:00Z
---

# ISSUE 0174: CI lint ineffassign and drift services test data race

- **Type**: bug
- **Status**: done
- **Priority**: medium
- **Labels**: [ci, drift]
- **Assignee**: lead
- **Related**: [0149](0149-ci-lint-staticcheck.md), [0159](0159-declare-services-instead-of-systemctl-hooks.md), [0168](0168-status-unmanaged-confd-full-path.md)
- **Related code**: [`internal/drift/confd.go`](../../internal/drift/confd.go), [`internal/drift/services_test.go`](../../internal/drift/services_test.go)
- **Closing commits**: none

## Summary

Both GitHub Actions CI jobs (`lint` and `test`) fail under `act`:

- `lint` (`golangci-lint` v2.14.0): `internal/drift/confd.go:46` reports `ineffectual assignment to absFull (ineffassign)` because `absFull := full` is overwritten in both branches of the following `if/else`.
- `test` (`go test -race ./...`): `TestCheck_services` in `internal/drift/services_test.go:31` races on `calls = append(calls, ...)` when `drift.Check` runs its two service probes concurrently across worker goroutines.

## Details

1. In `CheckConfD` (`internal/drift/confd.go`), assign `absFull, err := filepath.Abs(full)` directly and fall back to `filepath.Clean(full)` only when `err != nil`. No behavior changes.
2. In `TestCheck_services` (`internal/drift/services_test.go`), guard `calls` with a `sync.Mutex` inside the `pr.Run` probe stub so concurrent worker goroutines do not race on the slice.

Note: `act` accepts one `-j` job per invocation (passing `-j lint -j test` runs only `test`), so verification runs `act -j lint` and `act -j test` separately.

## Acceptance Criteria

- [x] `act -j lint` passes end to end (`golangci-lint` 0 issues and `gosec` 0 issues).
- [x] `act -j test` passes end to end (`go test -race ./...` and `go vet ./...`).
- [x] `go test -mod=vendor -race -count=5 ./...` and `go vet -mod=vendor ./...` pass.

## Out of Scope

- Changes to `.github/workflows/ci.yml` or linter configuration.
