//go:build !windows

package localstandalone

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/astronomer/astro-cli/pkg/airflowrt"
	"github.com/astronomer/astro-cli/pkg/localrt/rt"
)

func fixedNow() time.Time { return time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC) }

// collect records the system lines a start emits.
func collect() (cb rt.Callbacks, lines *[]string) {
	lines = &[]string{}
	return rt.Callbacks{OnLine: func(l rt.LogLine) { *lines = append(*lines, l.Text) }}, lines
}

// The key is created once, owner-only, in the form Fernet takes, and every
// later environment gets the same one: that is what lets a script's run in the
// same home decrypt what this Airflow saved.
func TestFernetEnvCreatesTheKeyOnceAndReusesIt(t *testing.T) {
	home := t.TempDir()

	first, found := envValue(fernetEnv(nil, home), fernetKeyEnv)
	require.True(t, found)
	raw, err := base64.URLEncoding.DecodeString(first)
	require.NoError(t, err, "a Fernet key is URL-safe base64")
	assert.Len(t, raw, fernetKeyBytes)

	info, err := os.Stat(filepath.Join(home, fernetKeyFile))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "the key decrypts the database beside it")

	second, _ := envValue(fernetEnv(nil, home), fernetKeyEnv)
	assert.Equal(t, first, second)
}

// A home an Airflow command made before the first start has its key in airflow.cfg, and
// the rows in its database are encrypted with it. The file starts from that
// key, or every saved connection would become unreadable.
func TestFernetEnvSeedsTheKeyFromAirflowCfg(t *testing.T) {
	home := t.TempDir()
	cfg := "[database]\nfernet_key = not-this-one\n\n[core]\ndags_folder = /x\nfernet_key = c2VlZGVkLWZyb20tYWlyZmxvdy1jZmctMzItYnl0ZXM=\n"
	require.NoError(t, os.WriteFile(filepath.Join(home, "airflow.cfg"), []byte(cfg), 0o600))

	got, _ := envValue(fernetEnv(nil, home), fernetKeyEnv)
	assert.Equal(t, "c2VlZGVkLWZyb20tYWlyZmxvdy1jZmctMzItYnl0ZXM=", got)
	data, err := os.ReadFile(filepath.Join(home, fernetKeyFile))
	require.NoError(t, err)
	assert.Equal(t, got, string(data))
}

// A key the user set is theirs: it passes through and no file is written.
func TestFernetEnvLeavesAKeyTheUserSet(t *testing.T) {
	home := t.TempDir()
	env := fernetEnv([]string{fernetKeyEnv + "=mine"}, home)
	got, _ := envValue(env, fernetKeyEnv)
	assert.Equal(t, "mine", got)
	assert.NoFileExists(t, filepath.Join(home, fernetKeyFile))
}

// A command run before any start creates no home just to hold a key.
func TestFernetEnvLeavesAMissingHomeAlone(t *testing.T) {
	home := filepath.Join(t.TempDir(), ".airflow")
	_, found := envValue(fernetEnv(nil, home), fernetKeyEnv)
	assert.False(t, found)
	assert.NoDirExists(t, home)
}

// An empty key file, from a write that never finished, holds no key anything
// was encrypted with, so it is replaced rather than leaving the start keyless.
func TestFernetEnvReplacesAnEmptyKeyFile(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, fernetKeyFile)
	require.NoError(t, os.WriteFile(path, nil, 0o600))

	key, found := envValue(fernetEnv(nil, home), fernetKeyEnv)
	require.True(t, found)
	assert.NotEmpty(t, key)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, key, string(data))
}

// Where hard links are refused, the key file is still created once, and a
// second writer keeps the first one's key.
func TestCreateKeyFileExclusiveKeepsTheFirstKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), fernetKeyFile)

	require.NoError(t, createKeyFileExclusive(path, "first"))
	require.NoError(t, createKeyFileExclusive(path, "second"))

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "first", string(data))
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

// The home keeps itself out of git, as Airflow's local runs make it, and a
// file someone edited is not rewritten.
func TestPrepareHomeWritesItsOwnGitignore(t *testing.T) {
	project := t.TempDir()
	home := filepath.Join(project, airflowrt.StandaloneDir)
	require.NoError(t, prepareHome(project, home, rt.Callbacks{}, fixedNow))
	data, err := os.ReadFile(filepath.Join(home, homeGitignore))
	require.NoError(t, err)
	assert.Equal(t, "*\n", string(data))

	require.NoError(t, os.WriteFile(filepath.Join(home, homeGitignore), []byte("*\n!keep\n"), 0o600))
	require.NoError(t, prepareHome(project, home, rt.Callbacks{}, fixedNow))
	data, err = os.ReadFile(filepath.Join(home, homeGitignore))
	require.NoError(t, err)
	assert.Equal(t, "*\n!keep\n", string(data))
}

// The old home is named, not moved: the start begins a fresh history in the
// new home and leaves the old one where it is.
func TestPrepareHomeNamesTheLegacyHomeAndLeavesIt(t *testing.T) {
	project := t.TempDir()
	legacy := filepath.Join(project, airflowrt.LegacyStandaloneDir, "airflow.db")
	write(t, legacy)
	home := filepath.Join(project, airflowrt.StandaloneDir)
	cb, lines := collect()

	require.NoError(t, prepareHome(project, home, cb, fixedNow))

	assert.FileExists(t, legacy)
	assert.NoFileExists(t, filepath.Join(home, "airflow.db"))
	require.Len(t, *lines, 1)
	assert.Contains(t, (*lines)[0], ".astro/standalone and is no longer used")
	assert.Contains(t, (*lines)[0], "astro local reset removes it")
}

// Without an old home there is nothing to say.
func TestPrepareHomeIsQuietWithoutALegacyHome(t *testing.T) {
	project := t.TempDir()
	cb, lines := collect()

	require.NoError(t, prepareHome(project, filepath.Join(project, airflowrt.StandaloneDir), cb, fixedNow))

	assert.Empty(t, *lines)
}
