package imageinstall

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Airflow and its core never install; nor does a Task SDK the project lists
// without a version, or one it does not list. Every line keeps its marker.
func TestApplyLeavesOutAirflow(t *testing.T) {
	for name, tc := range map[string]struct {
		deps string
		want []string
	}{
		"a bare Task SDK":           {`["apache-airflow==3.1.*", "Apache_Airflow-Core", "apache-airflow-task-sdk", "pandas"]`, []string{"pandas==2.2.3 ; python_version >= '3.10'"}},
		"a Task SDK with a version": {`["apache-airflow-task-sdk>=1.1", "pandas"]`, []string{"apache-airflow-task-sdk==1.1.5", "pandas==2.2.3 ; python_version >= '3.10'"}},
	} {
		t.Run(name, func(t *testing.T) {
			lists, warnings, err := apply(&policyInput{
				pyproject: []byte("[project]\nname = 'p'\ndependencies = " + tc.deps + "\n"),
				pylock: []byte(`
[[packages]]
name = "apache-airflow"
version = "3.1.5"
[[packages]]
name = "apache-airflow-core"
version = "3.1.5"
[[packages]]
name = "apache-airflow-task-sdk"
version = "1.1.5"
[[packages]]
name = "pandas"
version = "2.2.3"
marker = "python_version >= '3.10'"
[[packages]]
name = "numpy"
version = "2.1.0"
marker = "python_version >= '3.10'"
`),
				baseInstalled: []string{},
			})
			require.NoError(t, err)
			assert.Empty(t, warnings)
			assert.Equal(t, tc.want, lists.Requirements)
			assert.Equal(t, []string{"numpy==2.1.0 ; python_version >= '3.10'"}, lists.Constraints)
		})
	}
}

// A routed package installs on its own, from every file the lock recorded
// for it: the line pins its version with the lock's marker, and the page lists
// each wheel and the sdist with its hash, without the URL's credentials, for
// pip in the image to pick from. It installs this way whether the project
// names it or it is only a dependency, unless the image already has it. The
// routed install takes no dependencies, so requirements.txt names it too, at
// the same version: the main install finds it installed and brings the
// dependencies it needs.
func TestApplyInstallsARoutedPackageFromTheLocksFiles(t *testing.T) {
	const pyproject = "[project]\nname = 'p'\ndependencies = ['fast', 'needs-dep']\n" +
		"[tool.uv.sources]\nfast = [{ index = 'acme', marker = \"sys_platform == 'linux'\" }]\ndep = { index = 'acme' }\nshipped = { index = 'acme' }\n"
	lists, warnings, err := apply(&policyInput{
		pyproject: []byte(pyproject),
		pylock: []byte(`
[[packages]]
name = "fast"
version = "1.0"
marker = "sys_platform == 'linux'"
sdist = { url = "https://acme.example/fast-1.0.tar.gz", hashes = { sha256 = "s0" } }
wheels = [
  { url = "https://acme.example/fast-1.0-cp312-cp312-manylinux_2_28_x86_64.whl", hashes = { sha256 = "x1" } },
  { url = "https://user:pw@acme.example/fast-1.0-cp312-cp312-manylinux_2_34_aarch64.whl", hashes = { sha256 = "a0" } },
]
[[packages]]
name = "needs-dep"
version = "3.0"
[[packages]]
name = "dep"
version = "2.0"
wheels = [{ url = "https://acme.example/dep-2.0-py3-none-any.whl", hashes = { sha256 = "p0" } }]
[[packages]]
name = "shipped"
version = "4.0"
wheels = [{ url = "https://acme.example/shipped-4.0-py3-none-any.whl", hashes = { sha256 = "h0" } }]
`),
		baseInstalled: []string{"shipped==3.9"},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"fast==1.0 ; sys_platform == 'linux'", "dep==2.0"}, lists.Routed)
	assert.Equal(t, []string{
		"https://acme.example/fast-1.0-cp312-cp312-manylinux_2_28_x86_64.whl#sha256=x1",
		"https://acme.example/fast-1.0-cp312-cp312-manylinux_2_34_aarch64.whl#sha256=a0",
		"https://acme.example/fast-1.0.tar.gz#sha256=s0",
		"https://acme.example/dep-2.0-py3-none-any.whl#sha256=p0",
	}, lists.RoutedLinks)
	assert.Equal(t, []string{"fast==1.0 ; sys_platform == 'linux'", "needs-dep==3.0", "dep==2.0"}, lists.Requirements,
		"a routed package is in requirements.txt too, so the main install brings its dependencies")
	assert.Empty(t, lists.Constraints)
	assert.Len(t, warnings, 1, "the stripped credentials are warned of")
}

// A routed package the lock recorded no file of installs by name.
func TestApplyInstallsARoutedPackageByNameWithoutAFile(t *testing.T) {
	lists, _, err := apply(&policyInput{
		pyproject: []byte("[project]\nname = 'p'\ndependencies = ['bare']\n[tool.uv.sources]\nbare = { index = 'acme' }\n"),
		pylock:    []byte("[[packages]]\nname = \"bare\"\nversion = \"1.0\"\n"),
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"bare==1.0"}, lists.Requirements)
	assert.Empty(t, lists.Routed)
}

// statesVersion tells a requirement that limits its version from one that
// does not.
func TestStatesVersion(t *testing.T) {
	for req, want := range map[string]bool{
		"pandas":                        false,
		"pandas[sql]":                   false,
		"pandas ; python_version > '3'": false,
		"pandas @ https://x/p.whl":      false,
		"pandas>=2":                     true,
		"pandas[sql] ==2.2":             true,
		"pandas (>=2)":                  true,
		"apache-airflow-task-sdk~=1.1":  true,
	} {
		assert.Equal(t, want, statesVersion(req), req)
	}
}

// A URL's credentials are left out, and said to be, except an ssh URL's user
// with no password, which is the account ssh logs in as.
// A package from a URL installs from that file, carrying the lock's hash, so
// the image's installer refuses a file at that URL that is not the one the
// lock recorded. The hash joins a fragment the URL already has, and the
// marker follows it.
func TestApplyInstallsAURLSourceAtTheLocksHash(t *testing.T) {
	lists, _, err := apply(&policyInput{
		pyproject: []byte("[project]\nname = 'p'\ndependencies = ['fast', 'sub', 'bare']\n"),
		pylock: []byte(`
[[packages]]
name = "fast"
version = "1.0"
marker = "python_version >= '3.10'"
archive = { url = "https://user:pw@acme.example/fast-1.0.tar.gz", hashes = { sha256 = "f0" } }
[[packages]]
name = "sub"
version = "2.0"
archive = { url = "https://acme.example/sub-2.0.zip#subdirectory=pkg", hashes = { sha256 = "s0" } }
[[packages]]
name = "bare"
version = "3.0"
archive = { url = "https://acme.example/bare-3.0.tar.gz", hashes = { sha512 = "b0" } }
`),
		baseInstalled: []string{},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{
		"fast @ https://acme.example/fast-1.0.tar.gz#sha256=f0 ; python_version >= '3.10'",
		"sub @ https://acme.example/sub-2.0.zip#subdirectory=pkg&sha256=s0",
		"bare @ https://acme.example/bare-3.0.tar.gz",
	}, lists.Requirements)
}

func TestURLCleaner(t *testing.T) {
	for raw, tc := range map[string]struct {
		want     string
		stripped bool
	}{
		"ssh://git@github.com/org/repo.git":          {"ssh://git@github.com/org/repo.git", false},
		"git+ssh://git@github.com/org/repo.git":      {"git+ssh://git@github.com/org/repo.git", false},
		"ssh://git:pw@github.com/org/repo.git":       {"ssh://github.com/org/repo.git", true},
		"https://token@github.com/org/repo.git":      {"https://github.com/org/repo.git", true},
		"https://user:pw@acme.example/p-1.0.whl":     {"https://acme.example/p-1.0.whl", true},
		"https://files.pythonhosted.org/p/p-1.0.whl": {"https://files.pythonhosted.org/p/p-1.0.whl", false},
	} {
		c := &urlCleaner{}
		assert.Equal(t, tc.want, c.clean(raw), raw)
		assert.Equal(t, tc.stripped, c.stripped, raw)
	}
}

// A workspace member, which the lock lists as a directory, is refused like a
// path source.
func TestApplyRefusesAWorkspaceMember(t *testing.T) {
	_, _, err := apply(&policyInput{
		pyproject: []byte("[project]\nname = 'p'\ndependencies = ['member']\n[tool.uv.sources]\nmember = { workspace = true }\n"),
		pylock:    []byte("[[packages]]\nname = \"member\"\nversion = \"0.1.0\"\ndirectory = { path = \"packages/member\", editable = true }\n"),
	})
	require.ErrorIs(t, err, ErrLocalSource)
	assert.Contains(t, err.Error(), "member (packages/member)")
}

// A package the image does not install is not refused for coming from a path:
// here Airflow, which the image is, from a local wheel.
func TestApplyLetsALeftOutPackageComeFromAPath(t *testing.T) {
	lists, _, err := apply(&policyInput{
		pyproject: []byte("[project]\nname = 'p'\ndependencies = ['apache-airflow==3.3.*', 'six']\n"),
		pylock: []byte("[[packages]]\nname = \"apache-airflow\"\nversion = \"3.3.2\"\narchive = { path = \"stub/apache_airflow-3.3.2-py3-none-any.whl\" }\n" +
			"[[packages]]\nname = \"six\"\nversion = \"1.17.0\"\n"),
		baseInstalled: []string{},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"six==1.17.0"}, lists.Requirements)
}

// A project whose default index is Astronomer's routes nothing: every package
// installs by name through the image's own index, which is Astronomer's too,
// and Airflow's distributions are the runtime's in any case.
func TestReadProjectRoutesNothingThroughTheDefaultIndex(t *testing.T) {
	p, err := readProject([]byte("[project]\nname = 'demo'\ndependencies = ['apache-airflow==3.3.*', 'pandas']\n\n" +
		"[[tool.uv.index]]\nname = 'astronomer'\nurl = 'https://pip.astronomer.io/v2/'\ndefault = true\n"))
	require.NoError(t, err)
	assert.Empty(t, p.routed)
	assert.Contains(t, p.own, "pandas")
}

// A dependency keeps the extras [project] dependencies ask for, so the
// image's install brings the packages they need, which the constraints file
// pins but does not request. Extras merge across listings and normalize as
// PEP 685 compares them; constraints and a git reference's name take them as
// requirements do not, and an extra asked for only in optional-dependencies,
// which uv does not export, is left out.
func TestApplyKeepsTheExtrasDependenciesAskFor(t *testing.T) {
	const pyproject = "[project]\nname = 'p'\n" +
		"dependencies = ['common-ai[sql, Google_GenAI]>=1.3', 'common-ai[sql]; python_version >= \"3.12\"', 'tool[cli] @ git+https://example.com/tool', 'plain']\n" +
		"[project.optional-dependencies]\ndev = ['plain[docs]']\n"
	lists, warnings, err := apply(&policyInput{
		pyproject: []byte(pyproject),
		pylock: []byte(`
[[packages]]
name = "common-ai"
version = "1.3.0"
marker = "sys_platform == 'linux'"
[[packages]]
name = "sqlglot"
version = "30.21.0"
marker = "sys_platform == 'linux'"
[[packages]]
name = "tool"
vcs = { type = "git", url = "https://example.com/tool", commit-id = "abc" }
[[packages]]
name = "plain"
version = "1.0"
`),
		baseInstalled: []string{},
	})
	require.NoError(t, err)
	assert.Empty(t, warnings)
	assert.Equal(t, []string{
		"common-ai[google-genai,sql]==1.3.0 ; sys_platform == 'linux'",
		"tool[cli] @ git+https://example.com/tool@abc",
		"plain==1.0",
	}, lists.Requirements)
	assert.Equal(t, []string{"sqlglot==30.21.0 ; sys_platform == 'linux'"}, lists.Constraints)
}

// Extras of a package the image keeps at the runtime's version (Airflow, and
// what the runtime's constraints file pins) are asked for by name alone, so the
// install keeps that version and brings what they need, at the lock's versions.
func TestApplyKeepsTheExtrasOfWhatTheImageHas(t *testing.T) {
	lists, warnings, err := apply(&policyInput{
		pyproject: []byte("[project]\nname = 'p'\ndependencies = ['apache-airflow[snowflake]==3.4.*', 'SQLAlchemy[asyncio]', 'apache-airflow-core']\n"),
		pylock: []byte(`
[[packages]]
name = "apache-airflow"
version = "3.4.1"
[[packages]]
name = "apache-airflow-core"
version = "3.4.1"
[[packages]]
name = "apache-airflow-providers-snowflake"
version = "6.22.0"
[[packages]]
name = "sqlalchemy"
version = "2.0.59"
[[packages]]
name = "greenlet"
version = "3.5.6"
marker = "platform_machine == 'x86_64'"
`),
		runtimePins:   []string{"apache-airflow==3.4.1", "apache-airflow-core==3.4.1", "SQLAlchemy==2.0.59"},
		baseInstalled: []string{"apache-airflow==3.4.1", "apache-airflow-core==3.4.1", "SQLAlchemy==2.0.59"},
	})
	require.NoError(t, err)
	assert.Empty(t, warnings)
	assert.Equal(t, []string{"apache-airflow[snowflake]", "sqlalchemy[asyncio]"}, lists.Requirements)
	assert.Equal(t, []string{
		"apache-airflow-providers-snowflake==6.22.0",
		"greenlet==3.5.6 ; platform_machine == 'x86_64'",
	}, lists.Constraints)
}
