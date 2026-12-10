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

// A home that ran before the key file existed has its key in airflow.cfg, and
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

func TestPrepareHomeMovesTheLegacyHome(t *testing.T) {
	project := t.TempDir()
	write(t, filepath.Join(project, airflowrt.LegacyStandaloneDir, "airflow.db"))
	home := filepath.Join(project, airflowrt.StandaloneDir)
	cb, lines := collect()

	require.NoError(t, prepareHome(project, home, true, cb, fixedNow))

	assert.FileExists(t, filepath.Join(home, "airflow.db"), "the history moves with its database")
	assert.NoDirExists(t, filepath.Join(project, airflowrt.LegacyStandaloneDir))
	require.Len(t, *lines, 1)
	assert.Contains(t, (*lines)[0], "moved this project's local Airflow history from .astro/standalone to .airflow")
}

// Both present means the new home is in use; nothing is merged or deleted.
func TestPrepareHomeKeepsBothHomesWhenTheNewOneIsInUse(t *testing.T) {
	project := t.TempDir()
	legacy := filepath.Join(project, airflowrt.LegacyStandaloneDir, "airflow.db")
	current := filepath.Join(project, airflowrt.StandaloneDir, "airflow.db")
	write(t, legacy)
	write(t, current)
	cb, lines := collect()

	require.NoError(t, prepareHome(project, filepath.Join(project, airflowrt.StandaloneDir), true, cb, fixedNow))

	assert.FileExists(t, legacy)
	assert.FileExists(t, current)
	require.Len(t, *lines, 1)
	assert.Contains(t, (*lines)[0], "astro local reset removes it")
}

// A plan that puts the home elsewhere chose its place; the legacy home is not
// moved into it.
func TestPrepareHomeLeavesTheLegacyHomeForARelocatedHome(t *testing.T) {
	project := t.TempDir()
	legacy := filepath.Join(project, airflowrt.LegacyStandaloneDir, "airflow.db")
	write(t, legacy)
	home := filepath.Join(t.TempDir(), "elsewhere")
	cb, lines := collect()

	require.NoError(t, prepareHome(project, home, false, cb, fixedNow))

	assert.FileExists(t, legacy)
	assert.DirExists(t, home)
	assert.Empty(t, *lines)
}

// The home keeps itself out of git, as Airflow's local runs make it, and a
// file someone edited is not rewritten.
func TestPrepareHomeWritesItsOwnGitignore(t *testing.T) {
	project := t.TempDir()
	home := filepath.Join(project, airflowrt.StandaloneDir)
	require.NoError(t, prepareHome(project, home, true, rt.Callbacks{}, fixedNow))
	data, err := os.ReadFile(filepath.Join(home, homeGitignore))
	require.NoError(t, err)
	assert.Equal(t, "*\n", string(data))

	require.NoError(t, os.WriteFile(filepath.Join(home, homeGitignore), []byte("*\n!keep\n"), 0o600))
	require.NoError(t, prepareHome(project, home, true, rt.Callbacks{}, fixedNow))
	data, err = os.ReadFile(filepath.Join(home, homeGitignore))
	require.NoError(t, err)
	assert.Equal(t, "*\n!keep\n", string(data))
}
