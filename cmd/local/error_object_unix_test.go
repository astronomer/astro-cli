//go:build !windows

package local

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/astronomer/astro-cli/cmd/cliout"
	"github.com/astronomer/astro-cli/internal/plan"
)

// End to end through the root's reporting, as the binary runs it: one object on
// stdout, with kind and code, and the exit status unchanged.
func TestStartBlockedOnMissingEnvPublishesKindAndCode(t *testing.T) {
	isolateEnvSources(t, "ASTRO_TEST_UNSET_API_URL")
	d, stdout, _ := stoppedProject(t, "")
	dir, err := d.WorkingDir()
	require.NoError(t, err)
	manifest := validManifest + "[tool.astro.env]\nASTRO_TEST_UNSET_API_URL = { secret = true }\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "pyproject.toml"), []byte(manifest), 0o600))

	err = execute(t, d, "local", "start", "-o", "json")
	var missing *plan.MissingEnvError
	require.ErrorAs(t, err, &missing)
	assert.Equal(t, cliout.ExitFailure, cliout.ExitCode(context.Background(), err))

	dec := json.NewDecoder(stdout)
	var got struct {
		Error   string `json:"error"`
		Code    int    `json:"code"`
		Kind    string `json:"kind"`
		Project string `json:"project"`
		Missing []any  `json:"missing"`
	}
	require.NoError(t, dec.Decode(&got), stdout.String())
	assert.False(t, dec.More(), "more than the one object on stdout: %s", stdout.String())
	assert.Equal(t, "env_missing", got.Kind)
	assert.Equal(t, 1, got.Code)
	assert.NotEmpty(t, got.Error)
	assert.Equal(t, dir, got.Project)
	assert.NotEmpty(t, got.Missing)
}
