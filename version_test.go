package once_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/intentd/once"
)

// migrations is a directory of two migrations, as an app's image has them.
func migrations(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "001_users.sql"), []byte("create table users"), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "seed"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "seed", "admin.sql"), []byte("insert admin"), 0o644))
	return dir
}

// The same files give the same version, wherever they are and whenever
// they were written; a changed, added or renamed file gives a new one.
func TestVersionFrom(t *testing.T) {
	a := migrations(t)
	v, err := once.VersionFrom(a)
	require.NoError(t, err)
	assert.Regexp(t, `^files-[0-9a-f]{12}$`, v)

	same, err := once.VersionFrom(migrations(t))
	require.NoError(t, err)
	assert.Equal(t, v, same, "the same files elsewhere, written at another time")

	require.NoError(t, os.WriteFile(filepath.Join(a, "001_users.sql"), []byte("create table users (id int)"), 0o644))
	changed, err := once.VersionFrom(a)
	require.NoError(t, err)
	assert.NotEqual(t, v, changed, "a file changed")

	b := migrations(t)
	require.NoError(t, os.WriteFile(filepath.Join(b, "002_orders.sql"), []byte("create table orders"), 0o644))
	added, err := once.VersionFrom(b)
	require.NoError(t, err)
	assert.NotEqual(t, v, added, "a file added")

	c := migrations(t)
	require.NoError(t, os.Rename(filepath.Join(c, "001_users.sql"), filepath.Join(c, "001_people.sql")))
	renamed, err := once.VersionFrom(c)
	require.NoError(t, err)
	assert.NotEqual(t, v, renamed, "a file renamed")
}

// A single file works as well as a directory; a missing path is an error.
func TestVersionFrom_FilesAndMistakes(t *testing.T) {
	dir := migrations(t)
	v, err := once.VersionFrom(filepath.Join(dir, "001_users.sql"))
	require.NoError(t, err)
	assert.Regexp(t, `^files-`, v)

	_, err = once.VersionFrom(filepath.Join(dir, "no-such-dir"))
	assert.Error(t, err, "a typo must not give every release the same version")

	_, err = once.VersionFrom()
	assert.Error(t, err)
}

// A mounted ConfigMap: files are links into a timestamped folder that
// differs in every pod. Two pods with the same files agree; new contents
// give a new version.
func TestVersionFrom_ConfigMap(t *testing.T) {
	mount := func(stamp, contents string) string {
		dir := t.TempDir()
		data := filepath.Join(dir, stamp)
		require.NoError(t, os.MkdirAll(data, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(data, "001_users.sql"), []byte(contents), 0o644))
		require.NoError(t, os.Symlink(stamp, filepath.Join(dir, "..data")))
		require.NoError(t, os.Symlink(filepath.Join("..data", "001_users.sql"), filepath.Join(dir, "001_users.sql")))
		return dir
	}
	a, err := once.VersionFrom(mount("..2026_12_05_09_10_11.111", "create table users"))
	require.NoError(t, err)
	b, err := once.VersionFrom(mount("..2026_12_05_09_10_12.222", "create table users"))
	require.NoError(t, err)
	assert.Equal(t, a, b, "two pods, the same ConfigMap, different timestamped folders")

	c, err := once.VersionFrom(mount("..2026_12_05_09_11_00.333", "create table users (id int)"))
	require.NoError(t, err)
	assert.NotEqual(t, a, c, "the ConfigMap changed")
}
