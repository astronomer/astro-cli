//go:build e2e

package e2e

import (
	"strings"
	"testing"
)

// A named Dag bundle takes the Dags of `astro deploy --dag-bundle` (1.x's
// --dag-bundle-name, still accepted) or of `astro bundle deploy --name`.
// Naming one where no Dags ship, or --name beside a mounted bundle's PATH or
// flags, is refused as a usage error before anything is read or contacted.
//
// Tier 0: every refusal happens while flags are checked.
func TestDeployDagBundleRefusals(t *testing.T) {
	tier(t, 0)

	parent := manifestProjectForDeploy(t)

	for _, tc := range []struct {
		name string
		args []string
		says string
	}{
		{"--dag-bundle with --image", []string{"deploy", "--image", "--dag-bundle", "nightly"}, "cannot use --dag-bundle with --image"},
		{"the 1.x spelling with --image", []string{"deploy", "--image", "--dag-bundle-name", "nightly"}, "cannot use --dag-bundle with --image"},
		{"an empty --dag-bundle", []string{"deploy", "--dag-bundle", ""}, "--dag-bundle cannot be empty"},
		{"--name with PATH", []string{"bundle", "deploy", "--name", "nightly", "./dbt"}, "cannot use --name with PATH"},
		{"--name with --mount-path", []string{"bundle", "deploy", "--name", "nightly", "--mount-path", "/usr/local/airflow/x"}, "cannot use --name with --mount-path"},
		{"an empty --name", []string{"bundle", "deploy", "--name", ""}, "--name cannot be empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := parent.forT(t)
			r := p.run(tc.args...).requireFailure()
			if !strings.Contains(r.Stderr, tc.says) {
				t.Errorf("the refusal should say %q\n%s", tc.says, r.output())
			}
		})
	}

	t.Run("the 1.x spelling says what to type instead", func(t *testing.T) {
		p := parent.forT(t)
		r := p.run("deploy", "--image", "--dag-bundle-name", "nightly").requireFailure()
		if !strings.Contains(r.Stderr, "--dag-bundle-name") || !strings.Contains(r.Stderr, "use --dag-bundle") {
			t.Errorf("a run passing the 1.x spelling should be told to use --dag-bundle\n%s", r.output())
		}
	})
}
