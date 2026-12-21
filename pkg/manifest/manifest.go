// Package manifest is the typed view of a project's pyproject.toml:
// [project] plus [tool.astro]. Load reads and validates a manifest;
// the tomledit subpackage edits one while preserving comments and layout.
//
// This is a shared sub-module: Astro Desktop is expected to adopt the
// manifest as its project definition, so the leaf rules apply. Two sections
// are deliberately exposed raw rather than typed here:
//
//   - [tool.astro.env] is parsed and validated by pkg/envschema, which this
//     module does not import, so Astro.Env carries the decoded section as
//     plain data and each consumer composes the two packages one layer up.
//   - [tool.astro.targets.*] is backend-specific by design — a target section
//     is meaningless to other targets — so Astro.Targets stays plain data and
//     each backend types its own section. The one check here is on the
//     section's keys, and it warns (Manifest.Warnings) rather than refuses.
//
// [tool.astro] is decoded by hand rather than through struct tags, because it
// is authored config: a misspelled key, a value of the wrong shape and a
// contradictory link are all things its author should be told about, each
// addressed by its dotted TOML key, and all of them at once.
//
// Links come out resolved. [tool.astro] may set a default workspace and a
// default target that every link inherits, and an absent target means "astro".
// Parse folds those defaults in, so each Link in Astro.Deployments already
// carries its own Workspace, Target and auth method — a consumer reads
// link.Workspace and never re-runs the fallback. The top-level defaults stay
// visible on Astro.Workspace and Astro.Target for a consumer that wants to
// show them.
package manifest

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"unicode"

	toml "github.com/pelletier/go-toml/v2"
)

// Manifest is the parsed pyproject.toml, the parts astro reads.
type Manifest struct {
	Project Project
	Astro   Astro
	UV      UV
	// Warnings are findings that do not stop a load, sorted like the problems
	// of a ValidationError: today, a [tool.astro.targets.<name>] key nothing
	// reads. A caller shows them where it would show the manifest's errors.
	Warnings []Problem

	// repair is what ParseForRepair let through: the Airflow-version problems
	// the manifest still has, and what a leftover [tool.astro] airflow line
	// says. Both are zero on a manifest Parse loaded.
	repair repairState
}

type repairState struct {
	airflowUnclear bool
	removedKey     string
}

// AirflowUnclear reports that the manifest's Airflow requirement does not
// state one version: it is missing, pins no single series, or states the
// version more than one way. Only a manifest ParseForRepair loaded can be in
// that state; Parse refuses it.
func (m *Manifest) AirflowUnclear() bool {
	return m.repair.airflowUnclear
}

// RemovedAirflowKey is the version a leftover [tool.astro] airflow line
// states, "" when there is none or it is not a version. Only a manifest
// ParseForRepair loaded can have one; it decides nothing, and is here for the
// edit that migrates it.
func (m *Manifest) RemovedAirflowKey() string {
	return m.repair.removedKey
}

// AstronomerIndexName is the name of the [[tool.uv.index]] entry `astro init`
// writes for Astronomer's builds of Airflow.
const AstronomerIndexName = "astronomer"

// UV is the [tool.uv] table, the fields astro reads. uv applies them to the
// project's own environment itself; astro reads them for the scratch
// environments it builds outside the project, which uv cannot see the project
// from, so a check there resolves the way the project does.
type UV struct {
	// ConstraintDependencies is [tool.uv] constraint-dependencies: version
	// limits on packages the project may pull in, without requiring them.
	ConstraintDependencies []string
	// Environments is [tool.uv] environments: the platform markers uv
	// resolves the lockfile for. Empty means every platform.
	Environments []string
	// Sources maps a package to the [[tool.uv.index]] URL its
	// [tool.uv.sources] entry names, for the entries that name an index.
	Sources map[string]string
	// AstronomerIndex is the URL of the [[tool.uv.index]] entry named
	// AstronomerIndexName, the one `astro init` writes for Astronomer's
	// builds, whether it is the project's default or explicit. Empty when
	// there is none.
	AstronomerIndex string
	// DirectURLs maps a package to the PEP 508 URL its [tool.uv.sources]
	// entry stands for, for the entries that name a git repository or a URL.
	DirectURLs map[string]string
	// RuntimeBuild and RuntimePython name the Astro Runtime build and the
	// Python the project's runtime constraints come from (RuntimeRecord):
	// "3.3-11" and "3.14". Empty when there is no record.
	RuntimeBuild, RuntimePython string
	// RuntimeConstraints are the constraint-dependencies lines the record
	// heads: the runtime's own, beside the +astro pins (SQLAlchemy's).
	RuntimeConstraints []string
	// ExcludeNewer is [tool.uv] exclude-newer as written: a date, a time or
	// a duration such as "1 week". Empty when the project sets none.
	ExcludeNewer string
	// Raw is the whole [tool.uv] table as decoded, nil when there is none.
	// The fields above are the ones astro reads; Raw is for a caller that has
	// to notice a change to any of uv's settings, including the many astro
	// does not interpret (override-dependencies, index-url, prerelease...).
	// Read-only: it is the decoder's map, not a copy.
	Raw map[string]any
}

// IndexPages are the per-package pages, the PEP 503 layout
// <index>/<package>/, of the indexes Sources names, and of Astronomer's index
// (AstronomerIndex) for each Astronomer build the constraints pin (AstroPin)
// that no source routes: a project with Astronomer's index as its default
// needs no source for them. They are for an install that happens outside the
// project, where uv cannot read [tool.uv.sources] or [[tool.uv.index]]: a page
// lists one package's files, so passing it as find-links scopes the index to
// that package the way the project's settings do.
//
//nolint:gocritic // a value receiver, as Astro Desktop calls it: UV outgrew the hugeParam limit after this shipped
func (u UV) IndexPages() []string {
	return u.indexPages(func(string) bool { return true })
}

// IndexPagesFor is IndexPages for the packages of deps alone: the page of each
// package a requirement in deps names, matched by distribution name
// (DistName). An install that never asks for a package has no use for its
// index, and reading the page anyway makes the install reach that index: a
// generated image installs deps without Airflow (WithoutAirflow), so the
// pages of the Airflow sources `astro init` writes are left out, and a build
// host that cannot reach Astronomer's index still builds.
//
//nolint:gocritic // a value receiver, as IndexPages has: pkg/manifest is Astro Desktop API
func (u UV) IndexPagesFor(deps []string) []string {
	wanted := make(map[string]bool, len(deps))
	for _, d := range deps {
		wanted[DistName(d)] = true
	}
	return u.indexPages(func(pkg string) bool { return wanted[DistName(pkg)] })
}

// indexPages are the pages of the sources whose package keep accepts, and of
// Astronomer's index for the Astronomer builds the constraints pin that no
// source routes. Only the index named AstronomerIndexName carries them: a
// default index of the project's own (a mirror) may not.
//
//nolint:gocritic // a value receiver, as its callers have
func (u UV) indexPages(keep func(pkg string) bool) []string {
	// where is keyed by DistName; spelled keeps a source's own spelling, which
	// its page is asked for as written.
	where := make(map[string]string, len(u.Sources))
	spelled := make(map[string]string, len(u.Sources))
	for pkg, index := range u.Sources {
		// uv reads a source's key as a package name, so apache_airflow and
		// Apache-Airflow are the one package the pins name.
		where[DistName(pkg)] = index
		spelled[DistName(pkg)] = pkg
	}
	if u.AstronomerIndex != "" {
		for _, c := range u.ConstraintDependencies {
			if !AstroPin(c) {
				continue
			}
			// Airflow 3's build of apache-airflow requires the same build of
			// core, which the pins leave to it; only Airflow 3 has a Task SDK.
			pkgs := []string{DistName(c)}
			if pkgs[0] == taskSDKDist {
				pkgs = append(pkgs, airflowCoreDist)
			}
			for _, pkg := range pkgs {
				if where[pkg] == "" {
					where[pkg] = u.AstronomerIndex
				}
			}
		}
	}
	pkgs := make([]string, 0, len(where))
	for pkg := range where {
		if keep(pkg) {
			pkgs = append(pkgs, pkg)
		}
	}
	sort.Strings(pkgs)
	pages := make([]string, 0, len(pkgs))
	for _, pkg := range pkgs {
		name := pkg
		if s := spelled[pkg]; s != "" {
			name = s
		}
		pages = append(pages, strings.TrimSuffix(where[pkg], "/")+"/"+name+"/")
	}
	return pages
}

// Project is the standard [project] table, the fields astro cares about.
type Project struct {
	Name           string
	RequiresPython string
	Dependencies   []string
}

// Astro is the [tool.astro] table. The Airflow version is not in it: the
// apache-airflow requirement in [project] dependencies states it, and
// Manifest.Airflow reads it from there.
type Astro struct {
	// Packages is [tool.astro] packages, the OS (apt) packages the project
	// needs at the system level — v1's packages.txt. Docker mode installs
	// them into the runtime image; standalone mode cannot and warns.
	Packages []string
	// Workspace is [tool.astro] workspace, the default workspace every astro
	// link inherits when the link sets none. Empty if unset. It is already
	// folded into each Link.Workspace; kept here for display.
	Workspace string
	// Domain is [tool.astro] domain, the Astro host Workspace and the
	// astro-auth links live on. Empty
	// if unset; read it through WorkspaceDomain, which applies the default, or
	// LoginDomain, which does not. It names the login a `source = "workspace"` value is read with and
	// an astro-auth deployment link proves itself with — see
	// docs/workspace-link.md.
	Domain string
	// Organization is [tool.astro] organization, the id of the Astro
	// organization Workspace lives in. Empty if unset; read it through
	// WorkspaceOrganization, which falls back to the login's own organization.
	// A login's token reads every organization the user belongs to, so naming
	// the workspace's lets a project be read without `astro organization
	// switch`. See docs/workspace-link.md.
	Organization string
	// Target is [tool.astro] target, the default target every link inherits
	// when the link sets none. Empty if unset (links then fall back to
	// "astro"). It is already folded into each Link.Target; kept here for
	// display.
	Target string
	// Deployments is the committed inventory of Airflows the project talks to,
	// [tool.astro.deployments.<name>], with every link's Workspace, Target and
	// auth method already resolved from the two levels.
	Deployments map[string]Link
	// Targets is [tool.astro.targets.<name>], decoded but untyped: target
	// config is backend-specific, so each backend types its own section. The
	// keys of the mwaa and composer sections are checked against the ones
	// their readers use, as warnings; see targetKeys.
	Targets map[string]map[string]any
	// Env is the decoded [tool.astro.env] section, untyped: its schema
	// belongs to pkg/envschema, which this package must not import.
	Env map[string]any
	// Pools is [tool.astro.pools], the Airflow pools a local start creates or
	// updates, by name. See pools.go.
	Pools map[string]Pool
	// Dockerfile is [tool.astro] dockerfile, a slash-separated project-relative
	// path (shape-validated only — see validate) to the
	// project's own Dockerfile — "tier 3" in the project design, the escape
	// hatch for a multi-stage build or anything else a manifest cannot
	// express. Empty is the common case and means the image is generated from
	// the Airflow requirement, Packages and [project] dependencies.
	//
	// DECLARED, rather than inferred from the file being on disk, and that is
	// the whole reason this key exists. Presence answers "is there a
	// Dockerfile", which is not the same question as "is it the build": a
	// conversion KEEPS a Dockerfile whose instructions it could not carry, and
	// with only presence to go on the desktop built from that file while
	// `astro local` generated an image over the runtime base and ignored it.
	// One project, two tools, two different images — the thing sharing a disk
	// contract is supposed to prevent.
	//
	// Docker mode runs this file as the build, and the Airflow requirement,
	// Packages and the rest of the dependency list stop describing the image.
	// The requirement is still required and still read: it gives standalone
	// mode its Airflow, and the runtime its generation when the file's FROM
	// line names none. A FROM line naming an Astro Runtime whose Airflow
	// disagrees with the requirement is refused wherever the project runs
	// (DockerfileRuntimeProblem), since standalone would install one Airflow
	// and the image run another. Standalone mode has no image and otherwise
	// ignores it.
	Dockerfile string
	// Runtime is [tool.astro] runtime, one Astro Runtime build ("3.3-8",
	// "13.11.0") the image is built from instead of the newest build of the
	// requirement's series. Empty is the common case. It selects the image
	// only: standalone installs the requirement, and Parse refuses a build
	// whose Airflow the tag shows to disagree with the requirement, or one
	// beside a Dockerfile. Read it as Manifest.Airflow().Runtime.
	Runtime string
	// BuildSecrets is [tool.astro] build-secrets, docker build --secret specs
	// for Dockerfile's build, as written. Parse refuses it without a
	// Dockerfile. Read it through BuildSecretSpecs.
	BuildSecrets []string
	// Deploy is [tool.astro.deploy], how the project deploys, with each
	// setting's default applied when the table leaves it out.
	Deploy Deploy
}

// Deploy is [tool.astro.deploy]: how every deploy of the project behaves,
// whoever runs it. These are the project's to decide and commit, which is
// why they are here and not CLI settings: a CI runner and every teammate
// read the same values.
type Deploy struct {
	// ClientRegistry is client-registry, the image repository
	// (registry[:port]/repository, no tag) `astro remote deploy` pushes the
	// Remote Execution client image to: the one the project's remote agents
	// pull from. Empty if unset. A link's own client-registry overrides it for
	// that link's Deployment (Link.ClientRegistry). Only its shape as a string
	// is checked here; the deploy checks it is a repository it can push to.
	ClientRegistry string
	// CosmosBoost is cosmos-boost, whether a deploy that uploads the project's
	// Dags generates Cosmos Boost files for the dbt projects among them into
	// the upload. True unless the table sets it false.
	CosmosBoost bool
	// GitMetadata is git-metadata, whether a deploy records the commit it
	// ships. True unless the table sets it false.
	GitMetadata bool
	// ShaAsTag is sha-as-tag, whether a deploy to Astro Private Cloud pushes
	// its image by digest rather than by tag. False unless set.
	ShaAsTag bool
}

// Link is one committed deployment link: an Airflow the project talks to,
// named. A link carries coordinates for something the CLI can look up
// (Deployment for astro and apc, Environment for mwaa and composer) or a URL
// for an Airflow with no control plane to ask — never both. No credential is ever
// stored here; Auth names how to prove yourself and the values themselves come
// from the environment at request time.
//
// Target and Workspace are already resolved: a link's own value if it set one,
// else the [tool.astro] default, and for Target "astro" when neither level
// sets it. An apc link's Workspace is always its own: [tool.astro] workspace
// names an Astro workspace, never an Astro Private Cloud one.
type Link struct {
	Target string
	// Workspace is the workspace the Deployment lives in: an Astro workspace on
	// an astro link, an Astro Private Cloud (Houston) workspace on an apc link.
	// The other kinds are not in a workspace.
	Workspace string
	// Deployment is the Deployment id on an astro link (Astro's) or an apc
	// link (Houston's).
	Deployment string
	// Domain is an apc link's Astro Private Cloud base domain, normalized by
	// NormalizeAPCDomain the way `astro login` stores an APC login, so it names
	// the login the link is reached with. Set on apc links only: an astro
	// link's host is [tool.astro] domain (Astro.LoginDomain).
	Domain string
	// Environment is the platform's own environment name on an mwaa or
	// composer link — the coordinate that stands in for Deployment there.
	Environment string
	// URL is an endpoint link's Airflow base URL, pasted because there is
	// nothing to discover it from: an OSS instance on a VM, a platform team's
	// shared Airflow.
	URL string
	// Auth is how the CLI proves itself to this link's Airflow, with Method
	// already resolved from the link's own auth table or its kind's default.
	Auth Auth
	// ClientRegistry is the repository `astro remote deploy` pushes this
	// link's Remote Execution client image to: the link's own client-registry,
	// else [tool.astro.deploy] client-registry. Set on astro links only, the
	// one kind with remote agents to pull it.
	ClientRegistry string
	// DagBundle is the named Dag bundle on this link's Deployment that
	// `astro bundle deploy` and `astro deploy` ship the project's Dags to,
	// instead of the Deployment's default bundle. Set on astro links only, the
	// one kind of Deployment with Dag bundles. A bundle belongs to one
	// Deployment, so there is no project-wide value to inherit.
	// `astro deploy --dag-bundle` and `astro bundle deploy --name` override it
	// for one run.
	DagBundle string
	// Default marks the link a command falls through to when nothing else
	// picked one: the last layer of the query commands' resolution rule, and
	// the entry `astro deploy` highlights in its prompt. It does not decide a
	// deploy — deploy always asks, and this only moves the cursor
	// (docs/instances.md, "Deploy always asks"). At most one link in a manifest may set
	// it.
	Default bool
}

// LinkKind is what a link points at. It is derived from the link's fields and
// never written in the manifest, so a consumer switches on Kind() rather than
// re-deriving the rule.
type LinkKind string

// The mwaa, composer and apc kinds are spelled the same as the targets that
// select them, deliberately: one vocabulary for where a link deploys and what
// it points at.
const (
	KindAstro    LinkKind = "astro"
	KindMWAA     LinkKind = "mwaa"
	KindComposer LinkKind = "composer"
	KindEndpoint LinkKind = "endpoint"
	// KindAPC is an Astro Private Cloud Deployment: a Houston Deployment id in
	// a Houston workspace, on the installation the link's domain names.
	KindAPC LinkKind = "apc"
)

// linkTargets is the closed set of targets a link may carry. The package
// targets are a wider set — `astro package oss` builds an artifact for an
// Airflow there is nothing to link to — so a link keeps its own list.
var linkTargets = []LinkKind{KindAstro, KindMWAA, KindComposer, KindAPC}

// Kind reports what the link points at: the apc target makes it an Astro
// Private Cloud link, a URL makes it an endpoint, the mwaa and composer
// targets make it a coordinate link on that platform, and anything else is an
// Astro link. The apc target is read before the URL, so a url on an apc link
// is refused as one (CodeURLOnAPCLink) rather than read as an endpoint.
//
//nolint:gocritic // hugeParam: the value receiver is the point — Kind() must be callable on a map element, which is not addressable
func (l Link) Kind() LinkKind {
	switch {
	case l.Target == string(KindAPC):
		return KindAPC
	case l.URL != "":
		return KindEndpoint
	case l.Target == string(KindMWAA):
		return KindMWAA
	case l.Target == string(KindComposer):
		return KindComposer
	default:
		return KindAstro
	}
}

// DefaultLink returns the link a command acts on when none is named: the one
// marked default = true — validation allows at most one — or, the interim
// rule, a project's only link, so a one-link project behaves the same whether
// that link is marked.
//
// It lives here because it is a fact about the manifest, and because both the
// deploy path and instance resolution ask it. Two copies of this rule would
// drift, and the day they did, `astro deploy` and `astro af dags list` would
// disagree about where a project points.
func DefaultLink(links map[string]Link) (string, Link, bool) {
	// Ranged by key: a link is a wide struct, and copying one per iteration to
	// read a single field is waste.
	for name := range links {
		if links[name].Default {
			return name, links[name], true
		}
	}
	if len(links) == 1 {
		for name := range links {
			return name, links[name], true
		}
	}
	return "", Link{}, false
}

// ErrNoAstroSection reports a pyproject.toml without a [tool.astro] table: a
// Python project, but not an astro project. Callers branch on it with
// errors.Is, typically to offer init or import.
var ErrNoAstroSection = errors.New("no [tool.astro] section")

// ErrNotFound reports that no pyproject.toml exists at the path given to
// Load. It wraps the underlying error, so errors.Is(err, fs.ErrNotExist)
// still holds.
var ErrNotFound = errors.New("pyproject.toml not found")

// ParseError reports a pyproject.toml that does not decode as TOML. Err is
// the go-toml error and carries the position.
type ParseError struct {
	Path string
	Err  error
}

func (e *ParseError) Error() string {
	if e.Path == "" {
		return fmt.Sprintf("parse pyproject.toml: %v", e.Err)
	}
	return fmt.Sprintf("parse %s: %v", e.Path, e.Err)
}

func (e *ParseError) Unwrap() error { return e.Err }

// ProblemCode names the rule a problem came from.
//
// The Reason beside it is a sentence for whoever wrote the manifest, and a
// sentence for a person is not a thing to branch on: it gets reworded, it
// will one day be translated, and a caller matching its text breaks both
// times. The code is what stays put, so a caller decides on the code and the
// prose improves freely.
//
// Shape and rule are both here, and the difference is which one repeats. A
// shape code — CodeRequired, CodeExpectedString — is one rule applied to
// whichever key is wrong, so many keys share it and the Key says which.
// A rule code belongs to one refusal and appears once.
//
// Values are written out rather than derived from the constant names,
// because they are the stable part: renaming a Go identifier must not change
// what a caller sees.
type ProblemCode string

const (
	// Shape: the value is not the kind of thing the key takes. One rule,
	// many keys.
	CodeRequired            ProblemCode = "required"
	CodeExpectedString      ProblemCode = "expected_string"
	CodeExpectedBool        ProblemCode = "expected_bool"
	CodeExpectedInteger     ProblemCode = "expected_integer"
	CodeExpectedTable       ProblemCode = "expected_table"
	CodeExpectedStringArray ProblemCode = "expected_string_array"
	CodeEmptyString         ProblemCode = "empty_string"
	CodeUnknownKey          ProblemCode = "unknown_key"
	// CodeControlCharacter is a string holding a control character other
	// than a tab or a line break (an escape, a bell, a lone carriage
	// return). The CLI prints manifest values in its messages, and a
	// terminal acts on those characters instead of showing them.
	CodeControlCharacter ProblemCode = "control_character"

	// The project and the [tool.astro] block.
	CodeProjectNameInvalid       ProblemCode = "project_name_invalid"
	CodeDockerfileSeparators     ProblemCode = "dockerfile_separators"
	CodeDockerfileOutsideProject ProblemCode = "dockerfile_outside_project"
	// CodeBuildSecretInvalid is a build-secrets entry that is not a docker
	// --secret spec naming an id and one source.
	CodeBuildSecretInvalid ProblemCode = "build_secret_invalid"
	// CodeBuildSecretsWithoutDockerfile is a build-secrets id other than
	// netrc with no dockerfile declared: a generated image has no build step
	// of the project's to mount it into.
	CodeBuildSecretsWithoutDockerfile ProblemCode = "build_secrets_without_dockerfile"
	// CodeTargetNotAName is [tool.astro] target given a table: the old
	// spelling of the backend-config section, which is its own block now.
	CodeTargetNotAName ProblemCode = "target_not_a_name"
	// CodeDomainWithoutWorkspace is [tool.astro] domain with no workspace and
	// no link that uses the Astro login: a host for nothing, most likely a
	// workspace line deleted and its domain left behind.
	CodeDomainWithoutWorkspace ProblemCode = "domain_without_workspace"
	// CodeDomainNotAHost is a domain, [tool.astro] domain or an apc link's,
	// that is not a host name alone (CheckDomain): one carrying a user, a
	// port, a path or a query names a different host once it is spliced into
	// the API's URL than the one it reads as.
	CodeDomainNotAHost ProblemCode = "domain_not_a_host"
	// CodeOrganizationWithoutWorkspace is [tool.astro] organization with no
	// workspace: it names the organization of the linked workspace, and there
	// is none.
	CodeOrganizationWithoutWorkspace ProblemCode = "organization_without_workspace"

	// The Airflow requirement in [project] dependencies, the one place a
	// project states its Airflow version.
	//
	// CodeAirflowMissing is a dependency list that names neither
	// apache-airflow nor apache-airflow-core.
	CodeAirflowMissing ProblemCode = "airflow_missing"
	// CodeAirflowUnpinned is an Airflow requirement that pins no single
	// series: a range, a direct URL, a bare name.
	CodeAirflowUnpinned ProblemCode = "airflow_unpinned"
	// CodeAirflowAmbiguous is a dependency list that states the version more
	// than one way: both distributions, or one pinned twice differently.
	CodeAirflowAmbiguous ProblemCode = "airflow_ambiguous"
	// CodeAirflowCoreBeforeThree is an apache-airflow-core requirement
	// pinning Airflow 2, which that distribution was never published for.
	CodeAirflowCoreBeforeThree ProblemCode = "airflow_core_before_three"
	// CodeDependenciesDynamic is [project] dynamic listing dependencies. The
	// Airflow version is a requirement in [project] dependencies, and PEP 621
	// forbids a static list beside a dynamic one, so there is nowhere to
	// state it.
	CodeDependenciesDynamic ProblemCode = "dependencies_dynamic"
	// CodeAirflowRemoved is a leftover [tool.astro] airflow, which no longer
	// decides anything. EditManifest still loads a manifest whose only
	// problems carry this code, so the edit that deletes the line can run.
	CodeAirflowRemoved ProblemCode = "airflow_removed"

	// [tool.astro] runtime, the one Astro Runtime build the image uses.
	//
	// CodeRuntimeInvalid is a value that is not one build: not a runtime tag,
	// or a floating one ("3.3") that names no build.
	CodeRuntimeInvalid ProblemCode = "runtime_invalid"
	// CodeRuntimeMismatch is a build whose Airflow, as far as the tag shows,
	// is not the requirement's: another series for an Airflow 3 tag, another
	// generation for either.
	CodeRuntimeMismatch ProblemCode = "runtime_mismatch"
	// CodeRuntimeWithDockerfile is runtime beside a declared dockerfile, whose
	// FROM line names the base instead, so runtime would pick nothing.
	CodeRuntimeWithDockerfile ProblemCode = "runtime_with_dockerfile"
	// CodeDockerfileAirflowMismatch is a declared Dockerfile whose FROM names
	// an Astro Runtime of another Airflow than the requirement: another series
	// for an Airflow 3 tag, another generation for an Airflow 2 one. Parse
	// never raises it, because it needs the file: DockerfileRuntimeProblem
	// does, and pkg/scaffold's CheckDockerfileAirflow is the reader every run
	// path calls.
	CodeDockerfileAirflowMismatch ProblemCode = "dockerfile_airflow_mismatch"

	// Links: what a deployment link may be called and what it must name.
	CodeLinkNeedsName               ProblemCode = "link_needs_name"
	CodeLinkNameReserved            ProblemCode = "link_name_reserved"
	CodeTargetUnusable              ProblemCode = "target_unusable"
	CodeInheritedTargetUnusable     ProblemCode = "inherited_target_unusable"
	CodeTargetNeedsEnvironment      ProblemCode = "target_needs_environment"
	CodeURLAndCoordinates           ProblemCode = "url_and_coordinates"
	CodeDeploymentOnEnvironmentLink ProblemCode = "deployment_on_environment_link"
	CodeEnvironmentRequired         ProblemCode = "environment_required"
	CodeEnvironmentOnAstroLink      ProblemCode = "environment_on_astro_link"
	CodeDeploymentRequired          ProblemCode = "deployment_required"
	CodeWorkspaceOnNonAstroLink     ProblemCode = "workspace_on_non_astro_link"
	CodeWorkspaceRequired           ProblemCode = "workspace_required"
	CodeMultipleDefaults            ProblemCode = "multiple_defaults"

	// An apc link: an Astro Private Cloud Deployment, which names its own
	// domain and workspace and inherits neither.
	//
	// CodeDomainRequired is an apc link with no domain: nothing else says
	// which installation its ids belong to.
	CodeDomainRequired ProblemCode = "domain_required"
	// CodeDomainOnNonAPCLink is domain on another kind of link. An astro
	// link's host is [tool.astro] domain and the other kinds have none, so
	// it is refused rather than ignored: a link must not look like it names a
	// host it is not reached on.
	CodeDomainOnNonAPCLink ProblemCode = "domain_on_non_apc_link"
	// CodeClientRegistryOnNonAstroLink is client-registry on a link that is
	// not an astro link. Only an Astro Deployment runs remote agents, which
	// pull the client image `astro remote deploy` pushes there.
	CodeClientRegistryOnNonAstroLink ProblemCode = "client_registry_on_non_astro_link"
	// CodeDagBundleOnNonAstroLink is dag-bundle on a link that is not an
	// astro link. Only an Astro Deployment has named Dag bundles for a deploy
	// to target.
	CodeDagBundleOnNonAstroLink ProblemCode = "dag_bundle_on_non_astro_link"
	// CodeEnvironmentOnAPCLink is environment on an apc link, which names a
	// Deployment instead.
	CodeEnvironmentOnAPCLink ProblemCode = "environment_on_apc_link"
	// CodeURLOnAPCLink is url on an apc link: its Airflow is the
	// Deployment's, never an address written down.
	CodeURLOnAPCLink ProblemCode = "url_on_apc_link"

	// A link's url.
	CodeURLInvalid  ProblemCode = "url_invalid"
	CodeURLNoScheme ProblemCode = "url_no_scheme"
	CodeURLNotHTTP  ProblemCode = "url_not_http"
	CodeURLNoHost   ProblemCode = "url_no_host"
	//nolint:gosec // G101 reads the name, not the value: this identifies a rule about credentials, it does not hold one
	CodeURLHasCredentials ProblemCode = "url_has_credentials"

	// A link's auth table.
	CodeAuthRequired          ProblemCode = "auth_required"
	CodeAuthMethodRequired    ProblemCode = "auth_method_required"
	CodeAuthMethodUnknown     ProblemCode = "auth_method_unknown"
	CodeAuthFieldNotForMethod ProblemCode = "auth_field_not_for_method"
	CodeAuthFieldRequired     ProblemCode = "auth_field_required"
	CodeAuthEnvNameInvalid    ProblemCode = "auth_env_name_invalid"
	CodeAuthCommandEmpty      ProblemCode = "auth_command_empty"
	CodeAuthPairIncomplete    ProblemCode = "auth_pair_incomplete"
	//nolint:gosec // G101: as above, a rule identifier
	CodeAuthNeedsCredentials ProblemCode = "auth_needs_credentials"
	CodeAuthTooManyPairs     ProblemCode = "auth_too_many_pairs"
	// CodeAuthAPCOnNonAPCLink is the apc method on another kind of link: the
	// method reads the Astro Private Cloud login for the link's domain, and
	// only an apc link names one.
	CodeAuthAPCOnNonAPCLink ProblemCode = "auth_apc_on_non_apc_link"

	// [tool.astro.pools].
	CodePoolNameInvalid  ProblemCode = "pool_name_invalid"
	CodePoolSlotsInvalid ProblemCode = "pool_slots_invalid"
	// CodeDefaultPoolDescription is a description on default_pool, which
	// Airflow 3 refuses to change.
	CodeDefaultPoolDescription ProblemCode = "default_pool_description"
)

// problemCodes is every code above, in declaration order — the closed set, in
// the package rather than in a test, so the tests that check the set (unique
// values, identifier spelling, each one reachable from some manifest) read it
// instead of keeping a second copy that a new code could be left out of.
var problemCodes = []ProblemCode{
	CodeRequired, CodeExpectedString, CodeExpectedBool, CodeExpectedInteger, CodeExpectedTable,
	CodeExpectedStringArray, CodeEmptyString, CodeUnknownKey, CodeControlCharacter,

	CodeProjectNameInvalid,
	CodeDockerfileSeparators, CodeDockerfileOutsideProject, CodeBuildSecretInvalid,
	CodeBuildSecretsWithoutDockerfile, CodeTargetNotAName, CodeDomainWithoutWorkspace,
	CodeDomainNotAHost, CodeOrganizationWithoutWorkspace,

	CodeAirflowMissing, CodeAirflowUnpinned, CodeAirflowAmbiguous,
	CodeAirflowCoreBeforeThree, CodeDependenciesDynamic, CodeAirflowRemoved,

	CodeRuntimeInvalid, CodeRuntimeMismatch, CodeRuntimeWithDockerfile,
	CodeDockerfileAirflowMismatch,

	CodeLinkNeedsName, CodeLinkNameReserved, CodeTargetUnusable,
	CodeInheritedTargetUnusable, CodeTargetNeedsEnvironment,
	CodeURLAndCoordinates, CodeDeploymentOnEnvironmentLink,
	CodeEnvironmentRequired, CodeEnvironmentOnAstroLink, CodeDeploymentRequired,
	CodeWorkspaceOnNonAstroLink, CodeWorkspaceRequired, CodeMultipleDefaults,

	CodeDomainRequired, CodeDomainOnNonAPCLink, CodeEnvironmentOnAPCLink, CodeURLOnAPCLink,
	CodeClientRegistryOnNonAstroLink, CodeDagBundleOnNonAstroLink,

	CodeURLInvalid, CodeURLNoScheme, CodeURLNotHTTP, CodeURLNoHost,
	CodeURLHasCredentials,

	CodeAuthRequired, CodeAuthMethodRequired, CodeAuthMethodUnknown,
	CodeAuthFieldNotForMethod, CodeAuthFieldRequired, CodeAuthEnvNameInvalid,
	CodeAuthCommandEmpty, CodeAuthPairIncomplete, CodeAuthNeedsCredentials,
	CodeAuthTooManyPairs, CodeAuthAPCOnNonAPCLink,

	CodePoolNameInvalid, CodePoolSlotsInvalid, CodeDefaultPoolDescription,
}

// Problem is one validation finding, addressed by the dotted TOML key it
// concerns.
type Problem struct {
	// Code names the rule, and is the part a caller may rely on. Reason is
	// the part a person reads; see ProblemCode for why they are separate.
	Code   ProblemCode
	Key    string
	Reason string
}

// ValidationError reports a manifest that decodes but does not validate.
// Problems are sorted by key and cover every finding, not just the first.
type ValidationError struct {
	Path     string
	Problems []Problem
}

// Error lists every problem, one keyed line each: a caller that prints the
// error shows the whole list, which is the promise the docs make about fixing
// a manifest in one pass.
func (e *ValidationError) Error() string {
	where := e.Path
	if where == "" {
		where = "pyproject.toml"
	}
	if len(e.Problems) == 1 {
		return fmt.Sprintf("invalid %s: %s: %s", where, e.Problems[0].Key, e.Problems[0].Reason)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "invalid %s: %d problems", where, len(e.Problems))
	for _, p := range e.Problems {
		fmt.Fprintf(&b, "\n  %s: %s", p.Key, p.Reason)
	}
	return b.String()
}

// Marker is the manifest's filename, and the file whose presence makes a
// directory a project root.
//
// It lives here rather than in the package that walks the tree looking for it,
// because it is a fact about the manifest rather than about discovery, and
// because every consumer that needs it is already holding this package: a
// caller joining a directory to a filename before calling Load should not have
// to import a project-discovery package to learn what that filename is. It was
// in internal/project, which put it out of reach of anything outside this
// repo — Astro Desktop spells it out a second time for exactly that reason.
const Marker = "pyproject.toml"

// Load reads and validates the manifest at path (a pyproject.toml). A
// missing file surfaces as ErrNotFound (which also satisfies
// errors.Is(err, fs.ErrNotExist)); other failure shapes are
// ErrNoAstroSection, ParseError, and ValidationError.
func Load(path string) (*Manifest, error) {
	m, err := load(path)
	if err == nil && len(m.Warnings) > 0 {
		if h := warningHandler.Load(); h != nil {
			(*h)(path, m.Warnings)
		}
	}
	return m, err
}

// warningHandler is SetWarningHandler's fn. Atomic, so a Load on one
// goroutine never races a Set on another.
var warningHandler atomic.Pointer[func(path string, warnings []Problem)]

// SetWarningHandler has Load hand fn the warnings of every manifest it loads,
// with the file's path, so a program shows them wherever it loads a project
// rather than at each call site. A warning is a key this build does not know,
// which a misspelling and a newer reader's key both are: a caller that
// dropped them would deploy or run without a word about what it ignored. nil,
// the default, hands them to no one; Manifest.Warnings holds them either way.
// It is meant to be set once, at startup, before any Load.
func SetWarningHandler(fn func(path string, warnings []Problem)) {
	if fn == nil {
		warningHandler.Store(nil)
		return
	}
	warningHandler.Store(&fn)
}

func load(path string) (*Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: %w", ErrNotFound, err)
		}
		return nil, err
	}
	m, err := Parse(data)
	if err != nil {
		switch e := err.(type) {
		case *ParseError:
			e.Path = path
		case *ValidationError:
			e.Path = path
		}
		return nil, err
	}
	return m, nil
}

// Parse decodes and validates a pyproject.toml held in memory. Load is
// Parse plus the file read; consumers with the bytes already in hand (an
// editor buffer, a test) call Parse directly.
func Parse(data []byte) (*Manifest, error) {
	return parse(data, false)
}

// ParseForRepair is Parse for a writer about to edit the manifest: a manifest
// whose only problems are with its Airflow version loads, so the edit that
// repairs them can run. Those are a leftover [tool.astro] airflow line
// (CodeAirflowRemoved) and a requirement that is missing, pins no single
// series, states the version twice, or pins apache-airflow-core to an Airflow 2
// (CodeAirflowMissing, CodeAirflowUnpinned, CodeAirflowAmbiguous,
// CodeAirflowCoreBeforeThree), alone or together: a manifest the key alone pinned,
// before the requirement became the version, has the first two. So do the
// problems of [tool.astro] runtime (CodeRuntimeInvalid, CodeRuntimeMismatch,
// CodeRuntimeWithDockerfile), which the edits that move or delete the line
// repair. Any other problem refuses it as Parse does. Readers use Parse.
//
// The manifest it returns may state no single Airflow, so Airflow() can be the
// zero value here, unlike on a manifest Parse loaded. AirflowUnclear and
// RemovedAirflowKey say what is left to repair.
func ParseForRepair(data []byte) (*Manifest, error) {
	return parse(data, true)
}

func parse(data []byte, repair bool) (*Manifest, error) {
	var f wireFile
	if err := toml.Unmarshal(data, &f); err != nil {
		return nil, &ParseError{Err: err}
	}
	if f.Tool.Astro == nil {
		return nil, ErrNoAstroSection
	}

	p := &parser{}
	m := &Manifest{Astro: p.astro(*f.Tool.Astro), UV: uvTable(f.Tool.UV)}
	m.UV.RuntimeBuild, m.UV.RuntimePython, m.UV.RuntimeConstraints = runtimeRecordOf(data, m.UV.ConstraintDependencies)
	if f.Project != nil {
		m.Project = Project{
			Name:           f.Project.Name,
			RequiresPython: f.Project.RequiresPython,
			Dependencies:   f.Project.Dependencies,
		}
		p.dynamicDeps = slices.Contains(f.Project.Dynamic, "dependencies")
	}
	p.validate(m)
	p.sortProblems()
	if len(p.problems) > 0 && (!repair || !onlyAirflowVersion(p.problems)) {
		return nil, &ValidationError{Problems: p.problems}
	}
	m.Warnings = p.warnings
	// A core entry pinned to an Airflow 2 names the wrong distribution, and a
	// runtime problem is about the build, not the version, so neither counts
	// here: the version the requirement states is still the one to read.
	m.repair.airflowUnclear = p.airflowUnclear()
	if s, ok := p.airflowKey.(string); ok && ValidAirflowVersion(s) {
		m.repair.removedKey = s
	}
	return m, nil
}

// airflowVersionCodes are the problems a repair of the Airflow version, or of
// the runtime build that has to agree with it, can fix, and so the ones
// ParseForRepair lets through.
//
// CodeDependenciesDynamic is not among them: no edit of the requirement can
// fix a manifest that has nowhere to put one, so a repair of it is refused
// with the manifest's own reason, and writes nothing.
var airflowVersionCodes = []ProblemCode{
	CodeAirflowRemoved, CodeAirflowMissing, CodeAirflowUnpinned, CodeAirflowAmbiguous, CodeAirflowCoreBeforeThree,
	CodeRuntimeInvalid, CodeRuntimeMismatch, CodeRuntimeWithDockerfile,
}

func onlyAirflowVersion(problems []Problem) bool {
	for _, pr := range problems {
		if !slices.Contains(airflowVersionCodes, pr.Code) {
			return false
		}
	}
	return true
}

// uvTable reads the [tool.uv] fields astro uses, skipping any value that is not
// the shape uv documents rather than reporting it: the table is uv's.
func uvTable(t map[string]any) UV {
	out := UV{
		ConstraintDependencies: stringList(t["constraint-dependencies"]),
		Environments:           stringList(t["environments"]),
		Raw:                    t,
	}
	if v, ok := t["exclude-newer"]; ok && v != nil {
		// A string as uv documents it, or a TOML date written bare.
		out.ExcludeNewer = strings.TrimSpace(fmt.Sprint(v))
	}
	urls := map[string]string{}
	indexes, _ := t["index"].([]any)
	for _, raw := range indexes {
		index, _ := raw.(map[string]any)
		name, _ := index["name"].(string)
		address, _ := index["url"].(string)
		if name != "" && address != "" {
			urls[name] = address
		}
		if name == AstronomerIndexName && address != "" {
			out.AstronomerIndex = address
		}
	}
	sources, _ := t["sources"].(map[string]any)
	for pkg, raw := range sources {
		source, _ := raw.(map[string]any)
		name, _ := source["index"].(string)
		if address, ok := urls[name]; ok {
			if out.Sources == nil {
				out.Sources = map[string]string{}
			}
			out.Sources[pkg] = address
		}
		if address, ok := directURL(source); ok {
			if out.DirectURLs == nil {
				out.DirectURLs = map[string]string{}
			}
			out.DirectURLs[DistName(pkg)] = address
		}
	}
	return out
}

func stringList(v any) []string {
	list, _ := v.([]any)
	var out []string
	for _, v := range list {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// astroRoot prefixes every key under the section this package owns.
const astroRoot = "tool.astro"

// The keys each table defines. A key that is a near-miss of one of them is a
// problem, and any other key a warning (unknownKeys): a misspelled `default`
// on the link meant to be the default would otherwise send a deploy somewhere
// else in silence, while a key a newer reader defines must not stop this one.
var (
	astroKeys  = []string{"airflow", "build-secrets", "deploy", "deployments", "dockerfile", "domain", "env", "organization", "packages", "pools", "runtime", "target", "targets", "workspace"}
	linkKeys   = []string{"auth", "client-registry", "dag-bundle", "default", "deployment", "domain", "environment", "target", "url", "workspace"}
	deployKeys = []string{"client-registry", "cosmos-boost", "git-metadata", "sha-as-tag"}
)

// ReservedLinkName is the word that means the Airflow running on this machine
// — the whole `astro local` surface — so a link may not take it. Nothing
// resolves it: a deployment called `local` would simply read as the machine to
// everyone who saw it, which is a name to refuse rather than a collision to
// arbitrate. It is exported so the resolver names the same string this package
// refuses, rather than the two agreeing by coincidence.
const ReservedLinkName = "local"

// parser accumulates the findings of one decode. Every helper takes the dotted
// key it is decoding, records a Problem when the value is the wrong shape, and
// returns the zero value, so the decode carries on and the caller reports
// every finding at once.
type parser struct {
	// airflowKey is the raw [tool.astro] airflow value, nil when absent. It
	// decides nothing; validate reports it, quoting the requirement that does.
	airflowKey any
	// dynamicDeps is [project] dynamic listing dependencies, which leaves
	// nowhere to state the Airflow requirement.
	dynamicDeps bool
	problems    []Problem
	// warnings are findings that leave the manifest loadable; they reach the
	// caller as Manifest.Warnings.
	warnings []Problem
}

// sortProblems puts the findings in a fixed order. Links are decoded out of a
// map, so the order they were found in is random and the error text would
// differ run to run.
//
// Key first, because that is what a reader scans. Key alone would very nearly
// do — no two rules currently address the same key — but nothing enforces
// that and sort.Slice is not stable, so a second rule on some key would start
// randomizing the pair with no other sign. Code settles it, and settles it
// totally, since codes are unique.
//
// Warnings are sorted the same way, for the same reason: target sections are
// decoded out of a map too.
func (p *parser) sortProblems() {
	sortByKey(p.problems)
	sortByKey(p.warnings)
}

func sortByKey(problems []Problem) {
	sort.Slice(problems, func(i, j int) bool {
		if problems[i].Key != problems[j].Key {
			return problems[i].Key < problems[j].Key
		}
		return problems[i].Code < problems[j].Code
	})
}

func (p *parser) add(code ProblemCode, key, reason string) {
	p.problems = append(p.problems, Problem{Code: code, Key: key, Reason: reason})
}

// reported reports whether key already has a problem, so a later check on the
// same value does not report it a second time.
func (p *parser) reported(key string) bool {
	for i := range p.problems {
		if p.problems[i].Key == key {
			return true
		}
	}
	return false
}

func (p *parser) warn(code ProblemCode, key, reason string) {
	p.warnings = append(p.warnings, Problem{Code: code, Key: key, Reason: reason})
}

// astro decodes [tool.astro]. Links come last: they resolve against the
// defaults the section sets above them.
func (p *parser) astro(raw map[string]any) Astro {
	p.unknownKeys(astroRoot, raw, astroKeys)
	p.airflowKey = raw["airflow"]
	a := Astro{
		Packages:  p.packages(raw["packages"]),
		Workspace: p.str(astroRoot+".workspace", raw["workspace"]),
		Domain:    strings.TrimSpace(p.str(astroRoot+".domain", raw["domain"])),
		// Trimmed at decode for the reason Dockerfile is: a blank id names no
		// organization, and WorkspaceOrganization must fall back for it.
		Organization: strings.TrimSpace(p.str(astroRoot+".organization", raw["organization"])),
		Target:       p.defaultTarget(raw["target"]),
		Targets:      p.targets(raw["targets"]),
		Env:          p.table(astroRoot+".env", raw["env"]),
		Pools:        p.pools(raw["pools"]),
		// Trimmed at DECODE, not just in validate, because the stored value is
		// what consumers branch on. `dockerfile = " "` is non-empty to a
		// `declared != ""` test and names no file, so leaving it untrimmed here
		// would have let a whitespace declaration suppress the desktop's
		// presence fallback and take the project's real Dockerfile away.
		Dockerfile:   strings.TrimSpace(p.str(astroRoot+".dockerfile", raw["dockerfile"])),
		Runtime:      strings.TrimSpace(p.str(runtimeKey, raw["runtime"])),
		BuildSecrets: p.buildSecrets(raw["build-secrets"]),
		Deploy:       p.deploy(raw["deploy"]),
	}
	a.Deployments = p.links(raw["deployments"], &a)
	if a.Domain != "" && !p.reported(astroRoot+".domain") {
		if err := CheckDomain(a.Domain); err != nil {
			p.add(CodeDomainNotAHost, astroRoot+".domain", err.Error())
			a.Domain = ""
		}
	}
	if a.Domain != "" && a.Workspace == "" && !usesAstroLogin(a.Deployments) {
		p.add(CodeDomainWithoutWorkspace, astroRoot+".domain", "names the Astro host for a Workspace or an astro-auth Deployment link, and the project has neither")
	}
	if a.Organization != "" && a.Workspace == "" {
		p.add(CodeOrganizationWithoutWorkspace, astroRoot+".organization", "names the Organization of the linked Workspace, and the project links none")
	}
	return a
}

// usesAstroLogin reports whether any link proves itself with the Astro login,
// which is what gives [tool.astro] domain a use without a workspace.
func usesAstroLogin(links map[string]Link) bool {
	for name := range links {
		if links[name].Auth.Method == AuthAstro {
			return true
		}
	}
	return false
}

// DefaultWorkspaceDomain is the host a workspace link means when the manifest
// names none and ASTRO_DOMAIN does not either. Every manifest written before
// [tool.astro] domain existed links a production workspace, and a default that
// followed the current login would ask a dev host for a production id.
const DefaultWorkspaceDomain = "astronomer.io"

// WorkspaceDomain is the Astro host the linked workspace lives on, normalized
// the way `astro login` stores a login's domain so the two meet: [tool.astro]
// domain; else ASTRO_DOMAIN, the explicit override CI sets beside
// ASTRO_API_TOKEN and Astro Desktop reads as its own host; else
// DefaultWorkspaceDomain.
func (a *Astro) WorkspaceDomain() string {
	if d := a.LoginDomain(); d != "" {
		return d
	}
	return DefaultWorkspaceDomain
}

// WorkspaceOrganization is the organization the linked workspace is read
// under: [tool.astro] organization, else fallback, the organization of the
// login the read uses (the one stored for WorkspaceDomain). Both apps choose
// the organization through this, so a project reads the same workspace from
// either. A login's token reads every organization its user belongs to, so the
// manifest's organization needs no `astro organization switch`.
func (a *Astro) WorkspaceOrganization(fallback string) string {
	if a.Organization != "" {
		return a.Organization
	}
	return fallback
}

// LoginDomain is the Astro host whose login this project's Astro calls use:
// [tool.astro] domain, else ASTRO_DOMAIN, normalized. Empty when neither names
// one — unlike WorkspaceDomain there is no default, so a project that names no
// host uses the current login, whichever host that is.
func (a *Astro) LoginDomain() string {
	d := a.Domain
	if d == "" {
		d = os.Getenv("ASTRO_DOMAIN")
	}
	return NormalizeDomain(d)
}

// NormalizeAPCDomain reduces an Astro Private Cloud base domain as someone
// might write it to the form `astro login` stores an APC login under: lower
// case, with no scheme and no trailing slash, so "https://Astro.Corp.Example/"
// is "astro.corp.example". Unlike NormalizeDomain it keeps a leading "cloud."
// or "app.": `astro login` stores an APC login under the base domain as it was
// given, and a base domain may begin with either, so stripping one would name
// another installation.
func NormalizeAPCDomain(d string) string {
	d = strings.ToLower(strings.TrimSpace(d))
	d = strings.TrimPrefix(d, "https://")
	d = strings.TrimPrefix(d, "http://")
	return strings.TrimRight(d, "/")
}

// domainHost is a host name as CheckDomain takes one, after NormalizeAPCDomain:
// dot-separated labels of letters, digits, hyphens and underscores, none empty
// and none starting or ending with a hyphen. An IPv4 address is one.
var domainHost = regexp.MustCompile(`^[a-z0-9_]([a-z0-9_-]*[a-z0-9_])?(\.[a-z0-9_]([a-z0-9_-]*[a-z0-9_])?)*$`)

// CheckDomain is nil when d names a host and nothing else: a domain as
// `astro login` takes it, an Astro Private Cloud base domain, a manifest's
// domain. It is read as NormalizeAPCDomain reads it, so a copied URL
// ("https://cloud.astronomer.io/") and any case pass.
//
// A domain is spliced into the API's URL as its host (houston.<domain>,
// api.<domain>), so anything else in it moves the requests, and the token on
// them, to another host than the one it reads as: astro.example.com@other.example
// is a user and the host other.example, and a port, a path, a query or a
// fragment changes the URL around it. They are refused rather than escaped.
func CheckDomain(d string) error {
	if h := NormalizeAPCDomain(d); h != "" && domainHost.MatchString(h) {
		return nil
	}
	return fmt.Errorf("%q is not a domain: write the host name alone, as astro.example.com, with no user, port or path", strings.TrimSpace(d))
}

// NormalizeDomain reduces an Astro host as someone might write it — a copied
// URL, the cloud UI's host, mixed case — to the form `astro login` stores its
// login under: "https://cloud.astronomer.io/" is "astronomer.io". A
// domain written any other way names no stored login, and the fix the error
// suggests would store the next login under a different key again.
func NormalizeDomain(d string) string {
	d = strings.ToLower(strings.TrimSpace(d))
	d = strings.TrimPrefix(d, "https://")
	d = strings.TrimPrefix(d, "http://")
	d = strings.TrimRight(d, "/")
	return strings.TrimPrefix(d, "cloud.")
}

// defaultTarget reads [tool.astro] target, the default every link inherits. It
// is a target name; a table here is the old spelling of the backend-config
// section, which is [tool.astro.targets.<name>] now — one TOML key cannot be
// both a string and a table, which is why the config side moved.
func (p *parser) defaultTarget(v any) string {
	const key = astroRoot + ".target"
	if _, isTable := v.(map[string]any); isTable {
		p.add(CodeTargetNotAName, key, "is a target name; backend config lives in [tool.astro.targets.<name>]")
		return ""
	}
	return p.str(key, v)
}

// targetKeys is what the sections something reads may carry: the mwaa and
// composer coordinates pkg/awsauth and pkg/instancelocate look an environment
// up by (and pkg/scaffold writes), and the bucket `astro package mwaa` names in
// its upload command. A key outside these is almost always a misspelling of
// one, and a misspelled region reads as no region at all.
//
// astro and oss are targets too, but nothing reads their sections yet, so
// those stay open: reserved, carried through as plain data, and never
// warned about until a reader gives them a shape.
var targetKeys = map[string][]string{
	string(KindMWAA):     {"bucket", "region"},
	string(KindComposer): {"location", "project"},
}

// reservedTargets are the targets whose sections nothing reads yet.
var reservedTargets = []string{"astro", "oss", "apc"}

// targets decodes [tool.astro.targets], one plain-data section per backend.
//
// An unknown key in a section with a reader, or a section named for no
// target, is a warning rather than a problem, as an unknown key is everywhere
// in [tool.astro] (unknownKeys). These sections are open by design, so not
// even a near-miss of a known key is refused here.
func (p *parser) targets(v any) map[string]map[string]any {
	const key = astroRoot + ".targets"
	table := p.table(key, v)
	if len(table) == 0 {
		return nil
	}
	out := make(map[string]map[string]any, len(table))
	for name, cfg := range table {
		sectionKey := key + "." + name
		section := p.table(sectionKey, cfg)
		if section == nil {
			continue
		}
		out[name] = section
		known, read := targetKeys[name]
		switch {
		case read:
			for field := range section {
				if !slices.Contains(known, field) {
					p.warn(CodeUnknownKey, sectionKey+"."+field,
						fmt.Sprintf("unknown key, ignored: the %s section takes %s", name, strings.Join(known, ", ")))
				}
			}
		case !slices.Contains(reservedTargets, name):
			p.warn(CodeUnknownKey, sectionKey, "not a target, ignored: the targets are astro, mwaa, composer, apc and oss")
		}
	}
	return out
}

// links decodes [tool.astro.deployments], the named inventory.
func (p *parser) links(v any, a *Astro) map[string]Link {
	const key = astroRoot + ".deployments"
	table := p.table(key, v)
	if len(table) == 0 {
		return nil
	}
	out := make(map[string]Link, len(table))
	for name, raw := range table {
		switch name {
		case "":
			p.add(CodeLinkNeedsName, key, "a link needs a name")
			continue
		case ReservedLinkName:
			p.add(CodeLinkNameReserved, key+"."+name, "reserved: local always means the Airflow running on this machine; name the link something else")
			continue
		}
		linkKey := key + "." + name
		fields := p.table(linkKey, raw)
		if fields == nil {
			continue
		}
		out[name] = p.link(linkKey, fields, a)
	}
	return out
}

// link decodes and checks one link. The order matters: an unusable target is
// reported on its own, because every rule below it is a rule about a kind the
// target no longer names.
func (p *parser) link(key string, table map[string]any, a *Astro) Link {
	p.unknownKeys(key, table, linkKeys)
	own := p.str(key+".target", table["target"])
	link := Link{
		Target:      firstNonEmpty(own, a.Target, string(KindAstro)),
		Deployment:  p.str(key+".deployment", table["deployment"]),
		Environment: p.str(key+".environment", table["environment"]),
		URL:         p.str(key+".url", table["url"]),
		Default:     p.boolean(key+".default", table["default"]),
	}
	if !slices.Contains(linkTargets, LinkKind(link.Target)) {
		p.badTarget(key, link.Target, own != "")
		return link
	}
	kind := link.Kind()
	p.coordinates(key, kind, &link)
	link.Domain = p.domain(key, kind, table["domain"])
	link.Workspace = p.workspace(key, kind, table["workspace"], a.Workspace)
	link.Auth = p.auth(key+".auth", table["auth"], kind)
	link.ClientRegistry = p.linkClientRegistry(key, kind, table["client-registry"], a.Deploy.ClientRegistry)
	link.DagBundle = p.linkDagBundle(key, kind, table["dag-bundle"])
	if link.Auth.Method == AuthAPC && kind != KindAPC {
		p.add(CodeAuthAPCOnNonAPCLink, key+".auth.method", fmt.Sprintf("the apc method reads the Astro Private Cloud login for an apc link's domain; this is %s link", KindWithArticle(kind)))
	}
	return link
}

// domain decodes a link's domain, which an apc link must carry, normalized.
// A value that normalizes to nothing ("https://") is a missing domain. On any
// other kind it is a problem, as any key a link does not take always was.
func (p *parser) domain(key string, kind LinkKind, raw any) string {
	if kind != KindAPC {
		if raw != nil {
			reason := fmt.Sprintf("only an apc link sets domain, and this is %s link", KindWithArticle(kind))
			if kind == KindAstro {
				reason += ". An astro link's host is [tool.astro] domain"
			}
			p.add(CodeDomainOnNonAPCLink, key+".domain", reason)
		}
		return ""
	}
	const required = "required on an apc link: the Astro Private Cloud base domain, as astro login takes it (astro.example.com)"
	if raw == nil {
		p.add(CodeDomainRequired, key+".domain", required)
		return ""
	}
	written := p.str(key+".domain", raw)
	if written == "" {
		return "" // not a string, or empty: p.str said so
	}
	d := NormalizeAPCDomain(written)
	if d == "" {
		p.add(CodeDomainRequired, key+".domain", required)
		return ""
	}
	if err := CheckDomain(d); err != nil && !p.reported(key+".domain") {
		p.add(CodeDomainNotAHost, key+".domain", err.Error())
		return ""
	}
	return d
}

// KindWithArticle is a kind as a sentence reads it, article included: "an
// astro", "a composer", "an apc", and "a url" for an endpoint, which a url is
// what makes. Both the parser's messages and the CLI's link commands word a
// kind through it.
func KindWithArticle(kind LinkKind) string {
	switch kind {
	case KindComposer:
		return "a composer"
	case KindEndpoint:
		return "a url"
	case KindAstro, KindMWAA, KindAPC:
	}
	return "an " + string(kind)
}

// badTarget says where the target came from, because the fix differs: the
// link's own key, or the [tool.astro] default it inherited.
func (p *parser) badTarget(key, target string, own bool) {
	const supported = "; supported: astro, mwaa, composer, apc, in lower case"
	if own {
		p.add(CodeTargetUnusable, key+".target", fmt.Sprintf("%q is not a target a link can use", target)+supported)
		return
	}
	p.add(CodeInheritedTargetUnusable, key+".target", fmt.Sprintf("inherits target = %q from [tool.astro], which is not a target a link can use", target)+supported)
}

// coordinates checks that the link names the one coordinate its kind uses, and
// only that one.
func (p *parser) coordinates(key string, kind LinkKind, link *Link) {
	if kind == KindAPC {
		p.apcCoordinates(key, link)
		return
	}
	if link.URL != "" && link.Target != string(KindAstro) {
		p.add(CodeTargetNeedsEnvironment, key, fmt.Sprintf("target = %q names an environment, not a url: set environment = '<%s environment name>', or drop target for a plain url link", link.Target, link.Target))
		return
	}
	switch kind {
	case KindEndpoint:
		if link.Deployment != "" || link.Environment != "" {
			p.add(CodeURLAndCoordinates, key, "sets both a url and coordinates: a link takes either a url or Deployment/environment coordinates")
			return
		}
		p.url(key+".url", link.URL)
	case KindMWAA, KindComposer:
		if link.Deployment != "" {
			p.add(CodeDeploymentOnEnvironmentLink, key+".deployment", fmt.Sprintf("a %s link has no Astro Deployment id: name the environment with environment = '<%s environment name>'", kind, kind))
		}
		if link.Environment == "" {
			p.add(CodeEnvironmentRequired, key+".environment", fmt.Sprintf("required: the name of the %s environment", kind))
		}
	case KindAstro:
		if link.Environment != "" {
			p.add(CodeEnvironmentOnAstroLink, key+".environment", "only an mwaa or composer link sets environment; this is an astro link")
		}
		if link.Deployment == "" {
			p.add(CodeDeploymentRequired, key+".deployment", "required on an astro link: the Deployment id, or set target = 'mwaa' or target = 'composer' with an environment, or a url")
		}
	case KindAPC:
		// Checked by apcCoordinates, above.
	}
}

// apcCoordinates checks that an apc link names a Deployment, and neither an
// environment nor a url: its Airflow is that Deployment's.
func (p *parser) apcCoordinates(key string, link *Link) {
	if link.URL != "" {
		p.add(CodeURLOnAPCLink, key+".url", "an apc link names a Deployment and takes no url. For an Airflow no platform can look up, drop target for a plain url link")
	}
	if link.Environment != "" {
		p.add(CodeEnvironmentOnAPCLink, key+".environment", "only an mwaa or composer link sets environment; this is an apc link")
	}
	if link.Deployment == "" {
		p.add(CodeDeploymentRequired, key+".deployment", "required on an apc link: the Astro Private Cloud Deployment id")
	}
}

// url checks an endpoint link's address: it must be one the CLI can dial, and
// it must not smuggle a credential into a committed file.
func (p *parser) url(key, raw string) {
	u, err := url.Parse(raw)
	switch {
	case err != nil:
		p.add(CodeURLInvalid, key, fmt.Sprintf("%q is not a URL", raw))
	case u.Scheme == "":
		p.add(CodeURLNoScheme, key, fmt.Sprintf("%q has no scheme: write the address in full, like https://%s", raw, raw))
	case u.Scheme != "http" && u.Scheme != "https":
		p.add(CodeURLNotHTTP, key, fmt.Sprintf("%q is not an http(s) URL", raw))
	case u.Host == "":
		p.add(CodeURLNoHost, key, fmt.Sprintf("%q names no host", raw))
	case u.User != nil:
		p.add(CodeURLHasCredentials, key, "a url must not carry a username or password: name env vars instead, with auth = { method = 'basic', username-env = 'AIRFLOW_USER', password-env = 'AIRFLOW_PASSWORD' }")
	}
}

// workspace resolves the workspace, which only an astro or apc link has: the
// other kinds are not in a workspace, so setting one on them is a mistake. An
// astro link falls back to the [tool.astro] default; an apc link never does,
// because that default is an Astro workspace and an apc link's is Houston's.
func (p *parser) workspace(key string, kind LinkKind, raw any, fallback string) string {
	own := p.str(key+".workspace", raw)
	switch kind {
	case KindAstro:
	case KindAPC:
		if own == "" {
			p.add(CodeWorkspaceRequired, key+".workspace", "required on an apc link: the Astro Private Cloud Workspace id. An apc link does not inherit [tool.astro] workspace, which names an Astro Workspace")
		}
		return own
	case KindMWAA, KindComposer, KindEndpoint:
		if own != "" {
			p.add(CodeWorkspaceOnNonAstroLink, key+".workspace", fmt.Sprintf("only an astro or apc link has a Workspace; this is %s link", KindWithArticle(kind)))
		}
		return ""
	}
	ws := firstNonEmpty(own, fallback)
	if ws == "" {
		p.add(CodeWorkspaceRequired, key+".workspace", "no Workspace: set workspace on the link or a default with [tool.astro] workspace")
	}
	return ws
}

// DefaultDeploy is [tool.astro.deploy] when the project sets none of it: a
// deploy records its commit and generates Cosmos Boost files, and nothing else
// is on. A deploy with no project behaves as this. The zero Deploy is not it,
// since GitMetadata and CosmosBoost default on.
func DefaultDeploy() Deploy {
	return Deploy{CosmosBoost: true, GitMetadata: true}
}

// deploy decodes [tool.astro.deploy], applying each setting's default.
func (p *parser) deploy(v any) Deploy {
	const key = astroRoot + ".deploy"
	d := DefaultDeploy()
	table := p.table(key, v)
	if table == nil {
		return d
	}
	p.unknownKeys(key, table, deployKeys)
	d.ClientRegistry = strings.TrimSpace(p.str(key+".client-registry", table["client-registry"]))
	if raw, ok := table["git-metadata"]; ok {
		d.GitMetadata = p.boolean(key+".git-metadata", raw)
	}
	if raw, ok := table["cosmos-boost"]; ok {
		d.CosmosBoost = p.boolean(key+".cosmos-boost", raw)
	}
	d.ShaAsTag = p.boolean(key+".sha-as-tag", table["sha-as-tag"])
	return d
}

// linkClientRegistry is a link's client registry: its own client-registry,
// else fallback, the project's. Only an astro link has one; the key on any
// other kind is a problem, and the project's value does not reach it.
func (p *parser) linkClientRegistry(key string, kind LinkKind, raw any, fallback string) string {
	if kind != KindAstro {
		if raw != nil {
			p.add(CodeClientRegistryOnNonAstroLink, key+".client-registry",
				fmt.Sprintf("only an astro link's Deployment runs remote agents that pull a client image, and this is %s link", KindWithArticle(kind)))
		}
		return ""
	}
	return firstNonEmpty(strings.TrimSpace(p.str(key+".client-registry", raw)), fallback)
}

// linkDagBundle is a link's dag-bundle: the named Dag bundle its deploys ship
// the project's Dags to. Only an astro link has one; the key on any other
// kind is a problem. Unlike client-registry there is no project-wide value to
// fall back to, as a bundle belongs to one Deployment.
func (p *parser) linkDagBundle(key string, kind LinkKind, raw any) string {
	if kind != KindAstro {
		if raw != nil {
			p.add(CodeDagBundleOnNonAstroLink, key+".dag-bundle",
				fmt.Sprintf("only an Astro Deployment has named Dag bundles for a deploy to target, and this is %s link", KindWithArticle(kind)))
		}
		return ""
	}
	name := strings.TrimSpace(p.str(key+".dag-bundle", raw))
	// Blank is as empty as "": trimmed to nothing it would deploy to the
	// default bundle without a word.
	if s, ok := raw.(string); ok && s != "" && name == "" {
		p.add(CodeEmptyString, key+".dag-bundle", "must not be empty")
	}
	return name
}

// unknownKeys reports every key the table does not define: a problem when it
// is a near-miss of a key the table does define (nearMiss), and a warning,
// with the load going on without it, otherwise.
//
// A near-miss is a typo (nearMiss says how near). `defalt = true` on a link,
// or `client_registry`
// for client-registry, decodes to nothing, so the setting the author meant
// silently does not apply; it is refused, naming the key it was meant to be.
//
// Any other unknown key is a warning, so a project stays readable by an older
// build of this package. The file is committed and shared: a teammate on a
// newer CLI, or a newer Astro Desktop, can write a key this build has never
// heard of, and refusing the whole manifest over it would stop every older
// reader from starting, deploying or opening the project at all. That holds
// only while no new key is a near-miss of an older one in its table, which
// TestNoKeyIsANearMissOfAnother keeps true.
func (p *parser) unknownKeys(key string, table map[string]any, known []string) {
	for name := range table {
		if slices.Contains(known, name) {
			continue
		}
		if meant := nearMiss(name, known); meant != "" {
			p.add(CodeUnknownKey, key+"."+name, "not a key: did you mean "+meant+"?")
			continue
		}
		p.warn(CodeUnknownKey, key+"."+name, "unknown key, ignored: check its spelling, or whether a newer Astro CLI writes it")
	}
}

// str decodes an optional string. An absent key is the empty string and no
// problem; a key that is present must carry a non-empty string, since an empty
// value in authored config means someone meant something and got it wrong.
func (p *parser) str(key string, v any) string {
	if v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		p.add(CodeExpectedString, key, "expected a string")
		return ""
	}
	if s == "" {
		p.add(CodeEmptyString, key, "must not be empty")
		return ""
	}
	p.checkControl(key, s)
	return s
}

// checkControl records CodeControlCharacter when s holds a control character
// other than a tab, a newline, or the carriage return of a CRLF line break.
// The value is still returned by the caller as written: the problem fails the
// parse on its own, and an emptied value would add a second, misleading one
// (a domain "required" that the file does set).
func (p *parser) checkControl(key, s string) {
	if r, ok := controlCharacter(s); ok {
		p.add(CodeControlCharacter, key, fmt.Sprintf("holds the control character %U, which a terminal would act on when the CLI prints the value", r))
	}
}

// controlCharacter returns the first control character in s that is not a tab,
// a newline, or a carriage return ending a CRLF line break.
func controlCharacter(s string) (rune, bool) {
	for i, r := range s {
		switch {
		case r == '\t' || r == '\n':
		case r == '\r' && strings.HasPrefix(s[i+1:], "\n"):
		case unicode.IsControl(r):
			return r, true
		}
	}
	return 0, false
}

func (p *parser) boolean(key string, v any) bool {
	if v == nil {
		return false
	}
	b, ok := v.(bool)
	if !ok {
		p.add(CodeExpectedBool, key, "expected true or false")
	}
	return b
}

func (p *parser) table(key string, v any) map[string]any {
	if v == nil {
		return nil
	}
	t, ok := v.(map[string]any)
	if !ok {
		p.add(CodeExpectedTable, key, "expected a table")
		return nil
	}
	return t
}

// packages decodes [tool.astro] packages, an array of OS package names.
func (p *parser) packages(v any) []string {
	return p.stringArray(astroRoot+".packages", v, nil)
}

// stringArray decodes an optional array of non-empty strings. Each entry is
// checked in place so a problem carries the index of the entry that caused
// it, and check, when set, sees each entry with that indexed key.
func (p *parser) stringArray(key string, v any, check func(key, s string)) []string {
	if v == nil {
		return nil
	}
	items, ok := v.([]any)
	if !ok {
		p.add(CodeExpectedStringArray, key, "expected an array of strings")
		return nil
	}
	out := make([]string, 0, len(items))
	for i, item := range items {
		itemKey := fmt.Sprintf("%s[%d]", key, i)
		s, ok := item.(string)
		if !ok {
			p.add(CodeExpectedString, itemKey, "expected a string")
			continue
		}
		if strings.TrimSpace(s) == "" {
			p.add(CodeEmptyString, itemKey, "must be a non-empty string")
			continue
		}
		if check != nil {
			check(itemKey, s)
		}
		out = append(out, s)
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// projectNameRe is PEP 508's name grammar, which PEP 621 requires of
// [project].name.
var projectNameRe = regexp.MustCompile(`^(?i:[a-z0-9]|[a-z0-9][a-z0-9._-]*[a-z0-9])$`)

// airflowVersionRe accepts a full or partial version: "3", "3.1", "3.1.2".
var airflowVersionRe = regexp.MustCompile(`^\d+(\.\d+){0,2}$`)

// ValidAirflowVersion reports whether v is a version an Airflow requirement
// can pin: a full or partial version, "3", "3.1" or "3.1.2". A writer checks a
// pin with it before writing, so a bad one is refused with its own error.
func ValidAirflowVersion(v string) bool {
	return airflowVersionRe.MatchString(v)
}

// validate checks what the decode could not: the standard [project] table,
// which is typed, and the rules that span more than one key.
func (p *parser) validate(m *Manifest) {
	switch {
	case m.Project.Name == "":
		p.add(CodeRequired, "project.name", "required")
	case !projectNameRe.MatchString(m.Project.Name):
		p.add(CodeProjectNameInvalid, "project.name", "not a valid project name (letters, digits, -._; must start and end with a letter or digit)")
	}

	p.airflow(m)
	p.runtime(m)

	// The path has to stay inside the project, because the consumer joins it to
	// the project directory and hands the result to a docker build. An absolute
	// path or one climbing out with .. would make the build read a file the
	// project does not contain, which a manifest has no business asking for
	// even when its author is the one who wrote it.
	//
	// filepath.IsLocal is a LEXICAL check, and shape is all this validation
	// claims. It rejects absolute paths and every .. escape, including ones
	// laundered through a subdirectory (a/../../Dockerfile), and it says yes to
	// "." — so a consumer joining this to the project directory still has to
	// check it named a FILE. It also cannot see symlinks, so a link inside the
	// project pointing out of it passes here and resolves outside. That is not a
	// boundary this field can enforce anyway: anyone who can write the manifest
	// can write a Dockerfile with the same effect. The point is a well-defined
	// field, not a sandbox.
	//
	// It is stricter on Windows, where it also refuses the reserved device
	// names, so a manifest can in principle validate on one OS and not another
	// — the safe direction for a difference to run in, and `dockerfile = "NUL"`
	// is not a thing to keep portable.
	//
	// TrimSpace, because `dockerfile = " "` is non-empty to a consumer and names
	// no file. p.str does not trim and every reader tests against "", so a
	// whitespace-only declaration passed validation, then satisfied
	// `declared != ""` in the desktop and took the project's real Dockerfile
	// away — the exact outcome the presence fallback exists to prevent.
	// p.packages already treats a blank entry as a problem; this is that rule
	// for a scalar.
	if v := m.Astro.Dockerfile; v != "" {
		// Backslashes are refused on every platform, including the one where
		// they work. This manifest is committed and read on macOS, Linux and
		// Windows, and a backslash is a path separator on exactly one of them —
		// so `dockerfile = 'docker\Dockerfile'` resolves for the Windows user
		// who wrote it and is one filename containing a backslash to everyone
		// who pulls it, failing with a missing file they did not write. Refusing
		// it puts the error on the machine that can fix it. Forward slashes work
		// on Windows too, so nothing is lost.
		switch {
		case strings.Contains(v, "\\"):
			p.add(CodeDockerfileSeparators, astroRoot+".dockerfile", fmt.Sprintf("%q must use forward slashes", v))
		case !filepath.IsLocal(v):
			// Lexical, and it says yes to "." — a consumer that joins this to
			// the project directory has to check it is a file, not just that
			// something is there. See pkg/localrt.
			p.add(CodeDockerfileOutsideProject, astroRoot+".dockerfile", fmt.Sprintf("%q must be a path inside the project", v))
		}
	}
	if m.Astro.Dockerfile == "" {
		for _, spec := range m.Astro.BuildSecrets {
			if s, err := ParseBuildSecret(spec); err == nil && s.ID != "" && s.ID != RuntimeSecretID {
				p.add(CodeBuildSecretsWithoutDockerfile, buildSecretsKey, fmt.Sprintf("names secret %q, which only a declared dockerfile can mount in a RUN step. "+
					"A generated image mounts only a secret with id %s", s.ID, RuntimeSecretID))
				break
			}
		}
	}

	var defaults []string
	for name := range m.Astro.Deployments {
		if m.Astro.Deployments[name].Default {
			defaults = append(defaults, name)
		}
	}
	if len(defaults) > 1 {
		sort.Strings(defaults)
		p.add(CodeMultipleDefaults, astroRoot+".deployments", fmt.Sprintf("more than one link sets default = true (%s): at most one may be the default", strings.Join(defaults, ", ")))
	}
}

// wire types mirror the TOML spelling. [project] is standard packaging and
// decodes by tag; [tool.astro] arrives as plain data and parser types it, so
// that this package's own section can report a wrong shape as a keyed problem
// rather than a decode failure.
type wireFile struct {
	Project *wireProject `toml:"project"`
	Tool    wireTool     `toml:"tool"`
}

// Astro is a pointer so that a present-but-empty [tool.astro] is told apart
// from an absent one: go-toml leaves a plain map nil for both, and the
// difference decides between "not an astro project" and "a manifest to fix".
//
// UV is left as plain data because astro does not own [tool.uv]: a shape uv
// would reject is uv's to report, and must not stop astro loading the project.
type wireTool struct {
	Astro *map[string]any `toml:"astro"`
	UV    map[string]any  `toml:"uv"`
}

type wireProject struct {
	Name           string   `toml:"name"`
	RequiresPython string   `toml:"requires-python"`
	Dependencies   []string `toml:"dependencies"`
	Dynamic        []string `toml:"dynamic"`
}
