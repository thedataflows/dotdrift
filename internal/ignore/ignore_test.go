package ignore_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/thedataflows/dotdrift/internal/ignore"
)

func writeIgnoreFile(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func TestMatcher_gitignoreRules(t *testing.T) {
	root := t.TempDir()
	writeIgnoreFile(t, filepath.Join(root, ".ignore"), `# comment line

*.disabled
!keep.disabled
/root-only.txt
sub/anchored.conf
build/
a/**/z.conf
**/deep.tmp
logs/**
\#hash.txt
\!bang.txt
trail\ 
file?.log
item[0-9].txt
`)
	m := ignore.New(root)

	// Basename glob at any depth + negation
	require.True(t, m.Match(filepath.Join(root, "foo.disabled"), false))
	require.True(t, m.Match(filepath.Join(root, "nested", "bar.disabled"), false))
	require.False(t, m.Match(filepath.Join(root, "keep.disabled"), false))
	require.False(t, m.Match(filepath.Join(root, "nested", "keep.disabled"), false))
	require.False(t, m.Match(filepath.Join(root, "active.conf"), false))

	// Anchored patterns
	require.True(t, m.Match(filepath.Join(root, "root-only.txt"), false))
	require.False(t, m.Match(filepath.Join(root, "sub", "root-only.txt"), false))
	require.True(t, m.Match(filepath.Join(root, "sub", "anchored.conf"), false))
	require.False(t, m.Match(filepath.Join(root, "x", "sub", "anchored.conf"), false))

	// Directory-only trailing slash
	require.True(t, m.Match(filepath.Join(root, "build"), true))
	require.False(t, m.Match(filepath.Join(root, "build"), false))
	// Cannot re-include a file inside an excluded parent dir
	require.True(t, m.Match(filepath.Join(root, "build", "keep.disabled"), false))

	// Double-star globs
	require.True(t, m.Match(filepath.Join(root, "a", "z.conf"), false))
	require.True(t, m.Match(filepath.Join(root, "a", "b", "c", "z.conf"), false))
	require.True(t, m.Match(filepath.Join(root, "deep.tmp"), false))
	require.True(t, m.Match(filepath.Join(root, "x", "y", "deep.tmp"), false))
	require.True(t, m.Match(filepath.Join(root, "logs", "app.txt"), false))
	require.False(t, m.Match(filepath.Join(root, "logs"), true))

	// Escaped specials, ?, character class
	require.True(t, m.Match(filepath.Join(root, "#hash.txt"), false))
	require.True(t, m.Match(filepath.Join(root, "!bang.txt"), false))
	require.True(t, m.Match(filepath.Join(root, "trail "), false))
	require.True(t, m.Match(filepath.Join(root, "file1.log"), false))
	require.False(t, m.Match(filepath.Join(root, "file12.log"), false))
	require.True(t, m.Match(filepath.Join(root, "item5.txt"), false))
	require.False(t, m.Match(filepath.Join(root, "itema.txt"), false))
}

func TestMatcher_nestedOverridesShallow(t *testing.T) {
	root := t.TempDir()
	writeIgnoreFile(t, filepath.Join(root, ".ignore"), "*.disabled\n")
	writeIgnoreFile(t, filepath.Join(root, "modules", "env", ".ignore"), "!special.disabled\nlocal.bak\n")

	m := ignore.New(root)
	require.True(t, m.Match(filepath.Join(root, "modules", "env", "a.disabled"), false))
	require.False(t, m.Match(filepath.Join(root, "modules", "env", "special.disabled"), false))
	require.True(t, m.Match(filepath.Join(root, "modules", "env", "local.bak"), false))
	require.False(t, m.Match(filepath.Join(root, "modules", "other", "local.bak"), false))
	require.True(t, m.Match(filepath.Join(root, "modules", "other", "special.disabled"), false))
}

func TestCollectExcludes_includesIgnoreFilesAndMatches(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "modules", "env", "home")
	writeIgnoreFile(t, filepath.Join(root, ".ignore"), "*.disabled\n")
	writeIgnoreFile(t, filepath.Join(src, ".ignore"), "skipdir/\n!keep.disabled\n")
	writeIgnoreFile(t, filepath.Join(src, "ok.conf"), "ok")
	writeIgnoreFile(t, filepath.Join(src, "bad.disabled"), "bad")
	writeIgnoreFile(t, filepath.Join(src, "keep.disabled"), "keep")
	writeIgnoreFile(t, filepath.Join(src, "skipdir", "inside.conf"), "skip")

	excludes, err := ignore.CollectExcludes(root, src)
	require.NoError(t, err)
	require.Equal(t, []string{".ignore", "bad.disabled", "skipdir", "skipdir/**"}, excludes)
}
