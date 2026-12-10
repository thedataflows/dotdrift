package mise

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// envValue returns the last value set for key in env (later entries win).
func envValue(env []string, key string) (string, bool) {
	value, found := "", false
	for _, e := range env {
		if k, v, ok := strings.Cut(e, "="); ok && k == key {
			value, found = v, true
		}
	}
	return value, found
}

// Every ExecMise command builder must stop mise config discovery at the parent
// of the step directory. mise treats the ceiling as exclusive, so the step's own
// mise.toml still loads and the ancestor <state>/mise/mise.toml does not. The
// run operations are covered by TestExecMise_trustsGeneratedConfigDir. Non-root
// EUID makes DotfilesApplySudoCmd append elevatedEnv(): the ceiling must
// survive it.
func TestExecMise_ceilsDiscoveryAtStepParent(t *testing.T) {
	t.Setenv("MISE_CEILING_PATHS", "")
	swapEUID(t, 1000)
	fakeVersion := func(_ context.Context, _ string, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "--version" {
			return MinMiseVersion + "\n", nil
		}
		return "", nil
	}
	cmdOps := []struct {
		name  string
		build func(ctx context.Context, em *ExecMise, cfg string) (*exec.Cmd, error)
	}{
		{"DotfilesApplySudoCmd", func(ctx context.Context, em *ExecMise, cfg string) (*exec.Cmd, error) {
			return em.DotfilesApplySudoCmd(ctx, cfg, true, false)
		}},
		{"RunTaskCmd", func(ctx context.Context, em *ExecMise, cfg string) (*exec.Cmd, error) {
			return em.RunTaskCmd(ctx, cfg, "task")
		}},
	}
	for _, tc := range cmdOps {
		t.Run(tc.name, func(t *testing.T) {
			em := NewExecMise(&Mise{
				LookPath:   func(string) (string, error) { return "/fake/mise", nil },
				RunContext: fakeVersion,
			})
			cfgDir, cfg := generatedConfig(t)

			cmd, err := tc.build(context.Background(), em, cfg)
			require.NoError(t, err)

			got, found := envValue(cmd.Env, "MISE_CEILING_PATHS")
			require.True(t, found, "child env must carry MISE_CEILING_PATHS")
			require.Equal(t, filepath.Dir(cfgDir), got)
		})
	}
}

// A config in the filesystem root has no parent to use as ceiling, so the
// ceiling is not set.
func TestTrustEnv_noCeilingForRootDir(t *testing.T) {
	t.Setenv("MISE_CEILING_PATHS", "")

	env := trustEnv("/mise.toml")

	_, found := envValue(env, "MISE_CEILING_PATHS")
	require.False(t, found, "root directory has no parent ceiling: %v", env)
}

// Real mise: a broken [dotfiles] entry in <state>/mise/mise.toml must not
// affect the step in <state>/mise/dotfiles/mise.toml.
func TestExecMise_realMiseIgnoresAncestorConfig(t *testing.T) {
	if _, err := exec.LookPath("mise"); err != nil {
		t.Skip("mise not on PATH")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("MISE_CEILING_PATHS", "")

	configDir := filepath.Join(t.TempDir(), "mise")
	stepDir := filepath.Join(configDir, "dotfiles")
	require.NoError(t, os.MkdirAll(stepDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(configDir, "mise.toml"), []byte(
		"[dotfiles]\n\"~/.config/ancestor\" = { source = \"nonexistent/src\", mode = \"symlink\" }\n"), 0o644))
	stepConfig := filepath.Join(stepDir, "mise.toml")
	require.NoError(t, os.WriteFile(stepConfig, []byte("[dotfiles]\n"), 0o644))

	em := NewExecMise(DefaultMise())

	require.NoError(t, em.DotfilesApply(context.Background(), stepConfig, true, false))
}
