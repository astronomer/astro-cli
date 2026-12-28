package manifest

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestRequirementsWriteGitAndURLSourcesAsDirectReferences(t *testing.T) {
	m, err := Load(write(t, "[project]\nname = \"etl\"\ndependencies = [\n"+
		"  \"apache-airflow==3.3.*\",\n"+
		"  \"example-lib\",\n"+
		"  \"Example_Dbt_Tool[cli]>=0.7 ; python_version >= '3.12'\",\n"+
		"  \"tagged\",\n"+
		"  \"wheel\",\n"+
		"  \"local\",\n"+
		"  \"linux-only\",\n"+
		"  \"pinned @ https://example.com/pinned.whl\",\n"+
		"  \"pandas<3\",\n"+
		"]\n\n[tool.astro]\n\n"+
		"[tool.uv.sources]\n"+
		"example-lib = { git = \"https://github.com/example-org/example-lib.git\", rev = \"4bfeaf8\" }\n"+
		"example-dbt-tool = { git = \"https://github.com/example-org/example-dbt.git\", subdirectory = \"clients/python\", rev = \"f64d7b9\" }\n"+
		"tagged = { git = \"git+ssh://git@github.com/acme/tagged\", tag = \"v1\" }\n"+
		"wheel = { url = \"https://example.com/wheel-1.0-py3-none-any.whl\" }\n"+
		"local = { path = \"../local\" }\n"+
		"linux-only = { git = \"https://github.com/acme/linux-only\", marker = \"sys_platform == 'linux'\" }\n"+
		"pinned = { git = \"https://github.com/acme/pinned\" }\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"apache-airflow==3.3.*",
		"example-lib @ git+https://github.com/example-org/example-lib.git@4bfeaf8",
		"Example_Dbt_Tool[cli] @ git+https://github.com/example-org/example-dbt.git@f64d7b9#subdirectory=clients/python ; python_version >= '3.12'",
		"tagged @ git+ssh://git@github.com/acme/tagged@v1",
		"wheel @ https://example.com/wheel-1.0-py3-none-any.whl",
		"local",
		"linux-only",
		"pinned @ https://example.com/pinned.whl",
		"pandas<3",
	}
	if got := m.Requirements(); !reflect.DeepEqual(got, want) {
		t.Errorf("Requirements() =\n%#v\nwant\n%#v", got, want)
	}
}

func TestRequirementsWithoutSourcesAreTheDependencies(t *testing.T) {
	m, err := Load(write(t, "[project]\nname = \"etl\"\ndependencies = [\"apache-airflow==3.3.*\", \"pandas<3\"]\n\n[tool.astro]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Requirements(); !reflect.DeepEqual(got, m.Project.Dependencies) {
		t.Errorf("Requirements() = %#v, want the dependencies %#v", got, m.Project.Dependencies)
	}
}

func TestANetrcBuildSecretNeedsNoDockerfile(t *testing.T) {
	m, err := Load(write(t, "[project]\nname = \"p\"\ndependencies = [\"apache-airflow==3.3.*\"]\n\n[tool.astro]\nbuild-secrets = ['id=netrc,env=NETRC_CONTENT']\n"))
	if err != nil {
		t.Fatalf("a netrc secret without a dockerfile: %v", err)
	}
	if want := []string{"id=netrc,env=NETRC_CONTENT"}; !reflect.DeepEqual(m.Astro.BuildSecretSpecs(), want) {
		t.Errorf("BuildSecretSpecs() = %#v, want %#v", m.Astro.BuildSecretSpecs(), want)
	}
}

func TestRequirementsMatchNamesTheWayPEP503Does(t *testing.T) {
	m, err := Load(write(t, "[project]\nname = \"etl\"\ndependencies = [\"apache-airflow==3.3.*\", \"acme.lib [cli]>=1\"]\n\n[tool.astro]\n\n"+
		"[tool.uv.sources]\nacme-lib = { git = \"https://github.com/acme/lib\" }\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"apache-airflow==3.3.*", "acme.lib[cli] @ git+https://github.com/acme/lib"}
	if got := m.Requirements(); !reflect.DeepEqual(got, want) {
		t.Errorf("Requirements() = %#v, want %#v", got, want)
	}
}

func TestCheckLocalSources(t *testing.T) {
	for name, tc := range map[string]struct {
		deps, sources string
		// want are what the refusal names; none is no refusal.
		want []string
	}{
		"directory":       {`"mylib"`, `mylib = { path = "packages/mylib" }`, []string{"mylib (packages/mylib)"}},
		"wheel":           {`"mylib"`, `mylib = { path = "dist/mylib-1.0-py3-none-any.whl" }`, []string{"mylib (dist/mylib-1.0-py3-none-any.whl)"}},
		"sdist":           {`"mylib"`, `mylib = { path = "dist/mylib-1.0.tar.gz" }`, []string{"mylib (dist/mylib-1.0.tar.gz)"}},
		"editable":        {`"mylib"`, `mylib = { path = "../mylib", editable = true }`, []string{"mylib (../mylib)"}},
		"virtual":         {`"mylib"`, `mylib = { path = "packages/mylib", package = false }`, []string{"mylib (packages/mylib)"}},
		"workspace":       {`"mylib"`, `mylib = { workspace = true }`, []string{"mylib (workspace member)"}},
		"requirement":     {`"mylib[cli]>=1 ; python_version >= '3.12'"`, `mylib = { path = "packages/mylib" }`, []string{"mylib (packages/mylib)"}},
		"spelling":        {`"My_Local.Lib"`, `my-local-lib = { path = "packages/mylib" }`, []string{"my-local-lib (packages/mylib)"}},
		"source spelling": {`"my-local-lib"`, `My__Local-Lib = { path = "packages/mylib" }`, []string{"My__Local-Lib (packages/mylib)"}},
		"several, in the dependencies' order": {
			`"two", "one", "two ; sys_platform == 'linux'"`, "one = { path = \"a\" }\ntwo = { workspace = true }",
			[]string{"takes two (workspace member), one (a) from a path"},
		},
		"list of paths": {
			`"mylib"`, `mylib = [{ path = "linux.whl", marker = "sys_platform == 'linux'" }, { path = "mac.whl", marker = "sys_platform == 'darwin'" }]`,
			[]string{"mylib (linux.whl, mac.whl)"},
		},
		"list with an index": {
			`"mylib"`, `mylib = [{ index = "acme", marker = "sys_platform == 'linux'" }, { path = "packages/mylib", marker = "sys_platform == 'darwin'" }]`,
			[]string{"mylib (packages/mylib)"},
		},
		"list with git": {
			`"mylib"`, `mylib = [{ path = "packages/mylib", marker = "sys_platform == 'darwin'" }, { git = "https://github.com/acme/mylib", marker = "sys_platform == 'linux'" }]`,
			[]string{"mylib (packages/mylib)"},
		},
		"array of tables": {
			`"mylib"`, "[[tool.uv.sources.mylib]]\npath = \"packages/mylib\"\nmarker = \"sys_platform == 'linux'\"",
			[]string{"mylib (packages/mylib)"},
		},
		// uv locks a project dependency from the path here too.
		"limited to a group":        {`"mylib"`, `mylib = { path = "packages/mylib", group = "dev" }`, []string{"mylib (packages/mylib)"}},
		"beside a direct reference": {`"mylib @ https://example.com/mylib.whl"`, `mylib = { path = "packages/mylib" }`, []string{"mylib (packages/mylib)"}},

		"not a dependency": {`"pandas"`, `mylib = { path = "packages/mylib" }`, nil},
		"index, git and URL": {
			`"a", "b", "c", "d"`, "a = { index = \"acme\" }\nb = { git = \"https://github.com/acme/b\" }\nc = { url = \"https://example.com/c.whl\" }\n" +
				"d = [{ index = \"acme\", marker = \"sys_platform == 'linux'\" }, { git = \"https://github.com/acme/d\", marker = \"sys_platform == 'darwin'\" }]", nil,
		},
		"no sources": {`"mylib"`, "", nil},
	} {
		t.Run(name, func(t *testing.T) {
			m, err := Parse([]byte("[project]\nname = \"etl\"\ndependencies = [\"apache-airflow==3.3.*\", " + tc.deps + "]\n\n" +
				"[project.optional-dependencies]\nextra = [\"mylib\"]\n\n[dependency-groups]\ndev = [\"mylib\"]\n\n" +
				"[tool.astro]\n\n[tool.uv.sources]\n" + tc.sources + "\n"))
			if err != nil {
				t.Fatal(err)
			}
			err = CheckLocalSources(m.Project.Dependencies, m.UV.Raw, "MWAA", "Publish it")
			if tc.want == nil {
				if err != nil {
					t.Errorf("refused: %v", err)
				}
				return
			}
			if !errors.Is(err, ErrLocalSource) {
				t.Fatalf("CheckLocalSources() = %v, want ErrLocalSource", err)
			}
			for _, w := range append(tc.want, "MWAA cannot install", "Publish it") {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("%q does not say %q", err, w)
				}
			}
		})
	}
}
