---
type: Issue
title: "0171: remove dead Backend.Present package install methods"
description: Delete unused Backend.Present methods on Paru, Apt, Dnf, and noop after package installation moved to mise bootstrap.
tags: [issue, packages, cleanup]
timestamp: 2026-12-10T00:00:00Z
---

# ISSUE 0171: Remove dead Backend.Present package install methods

- **Type**: chore
- **Status**: done
- **Priority**: low
- **Labels**: [packages, cleanup]
- **Assignee**: lead
- **Related**: [0002](0002-mise-bootstrap-convergence.md)
- **Related code**: [`internal/packages/packages.go`](../../internal/packages/packages.go), [`internal/packages/apt.go`](../../internal/packages/apt.go)
- **Closing commits**: none

## Summary

`packagesStep.Run` delegates all package installs to `mise bootstrap`
(`GenerateBootstrapPackages`), leaving `Backend.Present` on `Paru`,
`Apt`, `Dnf`, and `noop` with zero production callers. Remove the dead
interface method, implementations, and test-only scaffolding.

## Acceptance Criteria

- [x] `Present` removed from `packages.Backend`, `Paru`, `Apt`, `Dnf`,
  and `noop`.
- [x] Test fakes and unit tests updated without losing context or
  streaming coverage on `Absent`.
- [x] Full `go test -mod=readonly -count=1 ./...` and
  `go vet -mod=vendor ./...` pass.
