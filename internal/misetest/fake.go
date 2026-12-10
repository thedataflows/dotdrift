// Package misetest provides test doubles for internal/mise.
package misetest

import "context"

// FakeRunner is a test-only mise.Runner double that records calls.
type FakeRunner struct {
	InstallCalled   bool
	DotfilesCalled  bool
	BootstrapCalled bool
	Yes             bool
	Force           bool
	Err             error
}

func (f *FakeRunner) EnsureAndInstall(_ context.Context, _ string) error {
	f.InstallCalled = true
	return f.Err
}

func (f *FakeRunner) DotfilesApply(_ context.Context, _ string, yes, force bool) error {
	f.DotfilesCalled = true
	f.Yes = yes
	f.Force = force
	return f.Err
}

func (f *FakeRunner) Bootstrap(_ context.Context, _ string, yes bool, _ ...string) error {
	f.BootstrapCalled = true
	f.Yes = yes
	return f.Err
}
