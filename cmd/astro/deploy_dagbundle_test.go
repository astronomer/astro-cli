package astro

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/astronomer/astro-cli/cmd/cliout"
	manifestdeploy "github.com/astronomer/astro-cli/internal/deploy"
	testUtil "github.com/astronomer/astro-cli/pkg/testing"
)

const manifestWithBundleLink = `[project]
name = "demo"
dependencies = ["apache-airflow==3.1.*"]

[tool.astro]
workspace = "clw-ws"

[tool.astro.deployments.prod]
deployment = "clx-dep"
dag-bundle = "nightly"

[tool.astro.deployments.dev]
deployment = "clx-dev"
`

func bundleDagResult() manifestdeploy.DagResult {
	return manifestdeploy.DagResult{WorkspaceID: "clw-ws", RuntimeVersion: "3.1-2", DagTarballVersion: "3-1690000000"}
}

// execBundleDeployOut runs astro bundle deploy under a root, beside astro
// deploy, and returns its stdout alone, so a json run's is the one object.
func execBundleDeployOut(args ...string) (string, error) {
	defer func() { workspaceID = "" }() // see execDeployCmd
	testUtil.SetupOSArgsForGinkgo()
	root := deployUnderRoot()
	var outBuf, errBuf bytes.Buffer
	root.AddCommand(newBundleRootCmd(&outBuf))
	root.SetOut(&outBuf)
	root.SetErr(&errBuf)
	err := cliout.Execute(context.Background(), root, append([]string{"bundle", "deploy"}, args...), &outBuf, nil)
	return outBuf.String(), err
}

// astro bundle deploy --name ships the project's Dags, and only its Dags, to
// that Dag bundle, and the result names the bundle in both modes.
func TestBundleDeployNameShipsTheDags(t *testing.T) {
	fake := &fakeCmdDeployer{dag: bundleDagResult()}
	setupManifestDeploy(t, fake)

	out, err := execBundleDeployOut("--name", "nightly", "--deployment", "prod")
	require.NoError(t, err)
	require.NotNil(t, fake.dagInput)
	assert.Nil(t, fake.imgInput, "a bundle deploy builds no image")
	assert.Equal(t, "nightly", fake.dagInput.DagBundle)
	assert.Empty(t, fake.dagInput.DagBundleLink, "the flag named it, not the link")
	assert.Contains(t, out, "Deployed Dags (version 3-1690000000) to Dag bundle nightly on prod (Deployment clx-dep).")

	fake.dagInput = nil
	out, err = execBundleDeployOut("--name", "nightly", "-d", "prod", "--no-dags-base-dir", "--output", "json")
	require.NoError(t, err)
	require.NotNil(t, fake.dagInput)
	assert.True(t, fake.dagInput.NoDagsBaseDir)
	m := decodeOneJSON(t, out)
	assert.Equal(t, "nightly", m["dag_bundle"])
	assert.Equal(t, "dag-only", m["type"])
}

// Without --name, the link's dag-bundle names the bundle, and --name
// overrides it for one run.
func TestBundleDeployTakesTheLinksDagBundle(t *testing.T) {
	fake := &fakeCmdDeployer{dag: bundleDagResult()}
	setupManifestDeployWith(t, fake, manifestWithBundleLink)

	out, err := execBundleDeployOut("--deployment", "prod", "--output", "json")
	require.NoError(t, err)
	require.NotNil(t, fake.dagInput)
	assert.Equal(t, "nightly", fake.dagInput.DagBundle)
	assert.Equal(t, "prod", fake.dagInput.DagBundleLink, "a refusal names the link that set it")
	assert.Equal(t, "nightly", decodeOneJSON(t, out)["dag_bundle"])

	_, err = execBundleDeployOut("--deployment", "prod", "--name", "weekly")
	require.NoError(t, err)
	assert.Equal(t, "weekly", fake.dagInput.DagBundle)
	assert.Empty(t, fake.dagInput.DagBundleLink)
}

// A bundle deploy never falls to the default bundle: a link with no
// dag-bundle, or a project with none on any link, is refused before anything
// ships, naming --name and astro deploy --dags.
func TestBundleDeployRefusesTheDefaultBundle(t *testing.T) {
	fake := &fakeCmdDeployer{dag: bundleDagResult()}
	setupManifestDeployWith(t, fake, manifestWithBundleLink)
	_, err := execBundleDeployOut("--deployment", "dev")
	require.Error(t, err)
	assert.True(t, cliout.IsUsage(err), err.Error())
	assert.Contains(t, err.Error(), "link dev, which sets no dag-bundle")
	assert.Contains(t, err.Error(), "pass --name <bundle>")
	assert.Contains(t, err.Error(), "astro deploy --dags")
	assert.Nil(t, fake.dagInput)

	// No link sets one: refused before a Deployment is resolved.
	fake = &fakeCmdDeployer{dag: bundleDagResult()}
	setupManifestDeploy(t, fake)
	_, err = execBundleDeployOut("--deployment", "prod")
	require.Error(t, err)
	assert.True(t, cliout.IsUsage(err), err.Error())
	assert.Contains(t, err.Error(), "pass --name <bundle>, or set dag-bundle on a link")
	assert.Nil(t, fake.dagInput)
}

// --name is a Dag bundle, so PATH and a mounted bundle's flags are refused
// with it, and --no-dags-base-dir is refused without one.
func TestBundleDeployNameRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"with PATH":         {[]string{"--name", "nightly", "./dbt"}, "cannot use --name with PATH"},
		"with --mount-path": {[]string{"--name", "nightly", "--mount-path", "/usr/local/airflow/x"}, "cannot use --name with --mount-path"},
		"with --type":       {[]string{"--name", "nightly", "--type", "dbt"}, "cannot use --name with --type"},
		"with --delete":     {[]string{"--name", "nightly", "--delete"}, "cannot use --name with --delete"},
		"with two":          {[]string{"--name", "nightly", "./dbt", "--cosmos-boost"}, "cannot use --name with PATH or --cosmos-boost"},
		"an empty name":     {[]string{"--name", ""}, "--name cannot be empty"},
		"base dir, mounted": {[]string{"--no-dags-base-dir", "--mount-path", "/usr/local/airflow/x"}, "cannot use --no-dags-base-dir with a bundle mounted at a path"},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &fakeCmdDeployer{dag: bundleDagResult()}
			setupManifestDeploy(t, fake)
			_, err := execBundleDeployOut(append(tc.args, "--deployment", "prod")...)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.True(t, cliout.IsUsage(err), err.Error())
			assert.Nil(t, fake.dagInput)
		})
	}
}

// --name outside a project's root has no Dags to ship.
func TestBundleDeployNameOutsideAProject(t *testing.T) {
	fake := &fakeCmdDeployer{dag: bundleDagResult()}
	setupManifestDeploy(t, fake)
	deployIn(t, t.TempDir())
	_, err := execBundleDeployOut("--name", "nightly", "--deployment", "clx-dep")
	require.Error(t, err)
	assert.Nil(t, fake.dagInput)
}

// astro deploy has no --dag-bundle, and 1.x's --dag-bundle-name is a
// tombstone naming astro bundle deploy --name.
func TestDeployHasNoDagBundleFlag(t *testing.T) {
	assert.Nil(t, NewDeployCmd().Flags().Lookup("dag-bundle"))
	assert.Nil(t, NewDeployCmd().Flags().Lookup("dag-bundle-name"))
}

// A deploy that names no bundle sends none and its JSON has no dag_bundle.
func TestDeployWithoutDagBundleSendsNone(t *testing.T) {
	fake := &fakeCmdDeployer{dag: bundleDagResult()}
	setupManifestDeploy(t, fake)

	out, err := execDeployCapture("--deployment", "prod", "--dags", "--output", "json")
	require.NoError(t, err)
	assert.Empty(t, fake.dagInput.DagBundle)
	_, has := decodeOneJSON(t, out)["dag_bundle"]
	assert.False(t, has, "a default-bundle deploy should omit dag_bundle")
}

// astro deploy reads the link's dag-bundle: a Dags-only deploy and a full one
// (image and Dags) ship to it, and a link with none ships to the default.
func TestDeployDagBundleFromTheLink(t *testing.T) {
	fake := &fakeCmdDeployer{dag: bundleDagResult()}
	setupManifestDeployWith(t, fake, manifestWithBundleLink)

	out, err := execDeployCapture("prod", "--dags", "--output", "json")
	require.NoError(t, err)
	assert.Equal(t, "nightly", fake.dagInput.DagBundle)
	assert.Equal(t, "prod", fake.dagInput.DagBundleLink, "a refusal names the link that set it")
	assert.Equal(t, "nightly", decodeOneJSON(t, out)["dag_bundle"])

	resetDeployFlagVars()
	_, err = execDeployCapture("dev", "--dags")
	require.NoError(t, err)
	assert.Empty(t, fake.dagInput.DagBundle)

	img := &fakeCmdDeployer{img: manifestdeploy.ImageResult{WorkspaceID: "clw-ws", RuntimeVersion: "3.1-2", ImageTag: "t1", DagTarballVersion: "3-1"}}
	setupManifestDeployWith(t, img, manifestWithBundleLink)
	out, err = execDeployCapture("prod")
	require.NoError(t, err)
	require.NotNil(t, img.imgInput)
	assert.Equal(t, "nightly", img.imgInput.DagBundle)
	assert.True(t, img.imgInput.IncludeDags)
	assert.Contains(t, out, "Deployed image (tag t1) and Dags (version 3-1) to Dag bundle nightly on prod")
}

// --image leaves the running Dags alone, so a link's bundle has nothing to
// apply to and the image deploys as it always did.
func TestDeployImageIgnoresTheLinksDagBundle(t *testing.T) {
	fake := &fakeCmdDeployer{img: manifestdeploy.ImageResult{WorkspaceID: "clw-ws", ImageTag: "t1"}}
	setupManifestDeployWith(t, fake, manifestWithBundleLink)

	_, err := execDeployCapture("prod", "--image")
	require.NoError(t, err)
	require.NotNil(t, fake.imgInput)
	assert.Empty(t, fake.imgInput.DagBundle)
}

// A deploy that ships no Dags says, once and on stderr, that the link's
// dag-bundle was not used. stdout stays the result alone, in json too.
func TestDeployImageNotesTheLinksSkippedDagBundle(t *testing.T) {
	const note = "dag-bundle = \"nightly\" under [tool.astro.deployments.prod] in pyproject.toml was not used: --image ships no Dags"
	for _, args := range [][]string{{"prod", "--image"}, {"prod", "--image", "--output", "json"}} {
		fake := &fakeCmdDeployer{img: manifestdeploy.ImageResult{WorkspaceID: "clw-ws", ImageTag: "t1"}}
		setupManifestDeployWith(t, fake, manifestWithBundleLink)
		out, errOut, err := execDeployIO("", args...)
		require.NoError(t, err)
		assert.Equal(t, 1, strings.Count(errOut, note), "%v: %s", args, errOut)
		assert.NotContains(t, out, "dag-bundle", "%v", args)
	}

	// No note for a link with none, nor for a deploy that ships Dags.
	for _, args := range [][]string{{"dev", "--image"}, {"prod", "--dags"}} {
		fake := &fakeCmdDeployer{img: manifestdeploy.ImageResult{WorkspaceID: "clw-ws"}, dag: bundleDagResult()}
		setupManifestDeployWith(t, fake, manifestWithBundleLink)
		_, errOut, err := execDeployIO("", args...)
		require.NoError(t, err)
		assert.NotContains(t, errOut, "was not used", "%v", args)
	}
}
