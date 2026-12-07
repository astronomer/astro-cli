//go:build e2e

package e2e

import (
	"strings"
	"testing"
)

// `astro bundle deploy --name` ships a project's Dags to a named Dag bundle;
// `astro deploy` has no flag for one. --name with a mounted bundle's PATH or
// flags is refused as a usage error before anything is read or contacted, and
// 1.x's `astro deploy --dag-bundle-name` is refused naming its replacement.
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
		{"--name with PATH", []string{"bundle", "deploy", "--name", "nightly", "./dbt"}, "cannot use --name with PATH"},
		{"--name with --mount-path", []string{"bundle", "deploy", "--name", "nightly", "--mount-path", "/usr/local/airflow/x"}, "cannot use --name with --mount-path"},
		{"an empty name", []string{"bundle", "deploy", "--name", ""}, "--name cannot be empty"},
		{"astro deploy --dag-bundle", []string{"deploy", "--dags", "--dag-bundle", "nightly"}, "unknown flag: --dag-bundle"},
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
		r := p.run("deploy", "--dags", "--dag-bundle-name", "nightly").requireFailure()
		if !strings.Contains(r.Stderr, "--dag-bundle-name was removed") || !strings.Contains(r.Stderr, "astro bundle deploy --name") {
			t.Errorf("a run passing the 1.x spelling should be told to use astro bundle deploy --name\n%s", r.output())
		}
	})
}
