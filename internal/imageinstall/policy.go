package imageinstall

import (
	"fmt"
	neturl "net/url"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/astronomer/astro-cli/pkg/imagebuild"
	"github.com/astronomer/astro-cli/pkg/manifest"
)

// The image's policy, applied to what uv says the lock installs: the runtime
// image's packages stay as it ships them; the project's own, and the packages
// the image lacks, get the lock's versions.
//
//   - Airflow and its core are left out: the image is Airflow. So is the Task
//     SDK, unless the project lists it with a version.
//   - So is every package the runtime's constraints file pins (SQLAlchemy, on
//     Airflow 3): the runtime decides those.
//   - Extras [project] dependencies ask of any of those are asked for by name
//     alone (apache-airflow[snowflake]): the install keeps the version the
//     image has, and brings what the extras need at the lock's versions.
//   - A package the project names itself, in dependencies,
//     optional-dependencies or a dependency group, goes into requirements.txt
//     at the lock's version, with the extras [project] dependencies ask for:
//     the packages those extras need are only constrained, so nothing else
//     requests them.
//   - Any other package the base image does not already have goes into the
//     lock's constraints file at the lock's version; one it has keeps the
//     runtime's tested version. When what the image has is not known (a
//     runtime that publishes no package list), no constraints are written,
//     and the install keeps whatever the image has that satisfies the
//     requirements, as pip and uv do.
//   - A package from git or a URL is a direct reference to the commit or file
//     the lock recorded; a URL's carries the lock's hash, which pip and uv
//     both check the file they download against. One a [tool.uv.sources]
//     entry routes to an index
//     installs before everything else, from the files the lock recorded for
//     it alone (InstallLists.Routed): pip, in the image, picks the one its
//     Python and platform take, and checks it against the lock's hash, so
//     the image's install never asks its own index for that name. It is in
//     requirements.txt too, at the same version, which the main install
//     finds already installed, so its dependencies install with the rest.
//     Everything else installs by name through the image's own index. A
//     package from a path on this machine, a path source or a workspace
//     member, is refused (ErrLocalSource): the image cannot reach it.
//   - A user or password in any of those URLs is left out, with one warning:
//     the lists land in an image layer and the build log, and the build
//     authenticates through the netrc secret.
//
// Each line keeps the lock's environment marker, so the image's own installer
// decides, for its own Python and platform, which of them apply.

// Distributions the policy treats by name.
const (
	airflowDist     = "apache-airflow"
	airflowCoreDist = "apache-airflow-core"
	taskSDKDist     = "apache-airflow-task-sdk"
)

// pylock is the part of a PEP 751 pylock.toml the policy reads.
type pylock struct {
	Packages []lockedPackage `toml:"packages"`
}

// lockedPackage is one [[packages]] entry of a pylock.toml.
type lockedPackage struct {
	Name      string       `toml:"name"`
	Version   string       `toml:"version"`
	Marker    string       `toml:"marker"`
	VCS       *lockedVCS   `toml:"vcs"`
	Archive   *lockedFile  `toml:"archive"`
	Directory *lockedDir   `toml:"directory"`
	Sdist     *lockedFile  `toml:"sdist"`
	Wheels    []lockedFile `toml:"wheels"`
}

// lockedVCS is a package's vcs table: the repository and the commit the lock
// recorded.
type lockedVCS struct {
	Type         string `toml:"type"`
	URL          string `toml:"url"`
	CommitID     string `toml:"commit-id"`
	Subdirectory string `toml:"subdirectory"`
}

// lockedFile is a wheel, an sdist or an archive: where it is, a URL or a
// path on this machine, and its hashes.
type lockedFile struct {
	URL    string            `toml:"url"`
	Path   string            `toml:"path"`
	Hashes map[string]string `toml:"hashes"`
}

// lockedDir is a package's directory table: a source tree on this machine, a
// path source or a workspace member.
type lockedDir struct {
	Path string `toml:"path"`
}

// localPath is where on this machine the lock takes pkg from, a path source
// or a workspace member, or "" when it comes from an index, git or a URL.
func localPath(pkg *lockedPackage) string {
	switch {
	case pkg.Directory != nil:
		return pkg.Directory.Path
	case pkg.Archive != nil && pkg.Archive.URL == "":
		return pkg.Archive.Path
	}
	return ""
}

// ErrLocalSource reports a package the lock, or [tool.uv.sources] when there
// is no lock to install from, takes from a path on this machine. An image
// cannot install one: its install reads indexes, git and URLs, before the
// project's files are in it.
var ErrLocalSource = manifest.ErrLocalSource

// localRemedy is what to do about an ErrLocalSource.
const localRemedy = "An image installs packages from an index, a git repository or a URL: publish it to an index and route it there with [tool.uv.sources], or point its source at git or a URL"

// projectNames are what the policy reads of pyproject.toml: the names the
// project lists itself, with whether it gives a version, and the packages a
// [tool.uv.sources] entry routes to an index.
type projectNames struct {
	// own maps each name the project lists, in dependencies,
	// optional-dependencies or a dependency group, to whether one of its
	// listings states a version.
	own map[string]bool
	// routed are the names a [tool.uv.sources] entry, or one of a list of
	// them, routes to an index.
	routed map[string]bool
	// extras maps each name [project] dependencies lists to the extras its
	// listings ask for. Those are the extras uv exports; one asked for only
	// in optional-dependencies or a dependency group is not.
	extras map[string][]string
}

// readProject reads projectNames from pyproject.toml's bytes.
func readProject(data []byte) (projectNames, error) {
	var doc struct {
		Project struct {
			Dependencies         []string            `toml:"dependencies"`
			OptionalDependencies map[string][]string `toml:"optional-dependencies"`
		} `toml:"project"`
		DependencyGroups map[string][]any `toml:"dependency-groups"`
		Tool             struct {
			UV struct {
				Sources map[string]any `toml:"sources"`
			} `toml:"uv"`
		} `toml:"tool"`
	}
	if err := toml.Unmarshal(data, &doc); err != nil {
		return projectNames{}, fmt.Errorf("reading pyproject.toml: %w", err)
	}
	p := projectNames{own: map[string]bool{}, routed: map[string]bool{}, extras: map[string][]string{}}
	add := func(req string) {
		name := manifest.DistName(req)
		p.own[name] = p.own[name] || statesVersion(req)
	}
	for _, r := range doc.Project.Dependencies {
		add(r)
		name := manifest.DistName(r)
		p.extras[name] = unionExtras(p.extras[name], requestedExtras(r))
	}
	for _, rs := range doc.Project.OptionalDependencies {
		for _, r := range rs {
			add(r)
		}
	}
	for _, rs := range doc.DependencyGroups {
		for _, r := range rs {
			// A group can also include another ({include-group = ...}).
			if s, ok := r.(string); ok {
				add(s)
			}
		}
	}
	for name, source := range doc.Tool.UV.Sources {
		entries, ok := source.([]any)
		if !ok {
			entries = []any{source}
		}
		for _, e := range entries {
			if table, ok := e.(map[string]any); ok && table["index"] != nil {
				p.routed[manifest.DistName(name)] = true
			}
		}
	}
	return p, nil
}

// requestedExtras are the extras req asks for, normalized as PEP 685 compares
// them: the names between the brackets after the distribution name.
func requestedExtras(req string) []string {
	rest := strings.TrimSpace(req)
	i := strings.IndexAny(rest, "[ \t<>=!~;@(")
	if i < 0 {
		return nil
	}
	rest = strings.TrimSpace(rest[i:])
	if !strings.HasPrefix(rest, "[") {
		return nil
	}
	inner, _, ok := strings.Cut(rest[1:], "]")
	if !ok {
		return nil
	}
	var extras []string
	for _, e := range strings.Split(inner, ",") {
		if e = strings.TrimSpace(e); e != "" {
			extras = append(extras, manifest.DistName(e))
		}
	}
	return extras
}

// unionExtras is the sorted set of the extras in a and b.
func unionExtras(a, b []string) []string {
	if len(b) == 0 {
		return a
	}
	merged := slices.Concat(a, b)
	slices.Sort(merged)
	return slices.Compact(merged)
}

// statesVersion reports a requirement that limits its version: a specifier
// after the name and extras, before any marker. A direct reference states
// none.
func statesVersion(req string) bool {
	rest := strings.TrimSpace(req)
	if i := strings.IndexAny(rest, "[ \t<>=!~;@("); i >= 0 {
		rest = rest[i:]
	} else {
		return false
	}
	if strings.HasPrefix(rest, "[") {
		if j := strings.Index(rest, "]"); j >= 0 {
			rest = rest[j+1:]
		}
	}
	rest, _, _ = strings.Cut(rest, ";")
	rest = strings.TrimSpace(rest)
	return rest != "" && strings.ContainsAny(rest[:1], "<>=!~(")
}

// policyInput is what the policy decides from.
type policyInput struct {
	// pyproject is the project's pyproject.toml, and pylock what `uv export
	// --format pylock.toml` printed of its lock.
	pyproject, pylock []byte
	// runtimePins are the lines of the runtime's constraints file, and
	// baseInstalled those of the image's freeze. A nil baseInstalled is not
	// known (not the same as an image with nothing in it).
	runtimePins, baseInstalled []string
	// packages are the project's OS packages ([tool.astro] packages).
	packages []string
}

// apply applies the image's policy to in, returning the lists and the
// warnings to show.
func apply(in *policyInput) (imagebuild.InstallLists, []string, error) {
	project, err := readProject(in.pyproject)
	if err != nil {
		return imagebuild.InstallLists{}, nil, err
	}
	var lock pylock
	if err := toml.Unmarshal(in.pylock, &lock); err != nil {
		return imagebuild.InstallLists{}, nil, fmt.Errorf("reading uv's export of uv.lock: %w", err)
	}
	skip := pinNames(in.runtimePins)
	skip[airflowDist], skip[airflowCoreDist] = true, true
	var installed map[string]bool
	if in.baseInstalled != nil {
		installed = pinNames(in.baseInstalled)
	}

	// leftOut reports a package the image does not install: Airflow, what
	// the runtime pins, a Task SDK the project gives no version, and what
	// the image has that the project does not name, at the runtime's tested
	// version.
	leftOut := func(name string) bool {
		versioned, own := project.own[name]
		return skip[name] || (name == taskSDKDist && !versioned) || (installed[name] && !own)
	}
	if err := refuseLocal(&lock, leftOut); err != nil {
		return imagebuild.InstallLists{}, nil, err
	}
	var lists imagebuild.InstallLists
	urls := &urlCleaner{}
	git := false
	for i := range lock.Packages {
		pkg := &lock.Packages[i]
		name := manifest.DistName(pkg.Name)
		if leftOut(name) {
			// The image has it at the runtime's version, so its extras are
			// asked for by name alone: the install keeps the version it has
			// and brings what the extras need, which only the constraints
			// would otherwise name.
			if extras := project.extras[name]; len(extras) > 0 {
				lists.Requirements = append(lists.Requirements, withMarker(withExtras(name, extras), pkg.Marker))
			}
			continue
		}
		_, own := project.own[name]
		requested := withExtras(pkg.Name, project.extras[name])
		refs := directRefs(pkg, requested, urls)
		switch {
		case len(refs) == 0 && project.routed[name] && hasFiles(pkg):
			// Installed first, alone and without its dependencies, from the
			// lock's files; then named in requirements.txt too, at the same
			// version, so the main install finds it there and installs the
			// dependencies it needs that the image lacks, at the lock's
			// versions.
			lists.Routed = append(lists.Routed, withMarker(pin(pkg.Name, pkg), pkg.Marker))
			lists.RoutedLinks = append(lists.RoutedLinks, fileLinks(pkg, urls)...)
			lists.Requirements = append(lists.Requirements, withMarker(pin(requested, pkg), pkg.Marker))
		case own || len(refs) > 0:
			if len(refs) == 0 {
				refs = []string{withMarker(pin(requested, pkg), pkg.Marker)}
			}
			lists.Requirements = append(lists.Requirements, refs...)
		case pkg.Version != "" && installed != nil:
			lists.Constraints = append(lists.Constraints, withMarker(pin(pkg.Name, pkg), pkg.Marker))
		}
		git = git || pkg.VCS != nil
	}
	lists.Packages = in.packages
	if git {
		lists.Packages = imagebuild.WithGit(lists.Packages)
	}
	var warnings []string
	if urls.stripped {
		warnings = append(warnings, "the image build leaves out a URL's user and password: give the build a netrc secret instead")
	}
	return lists, warnings, nil
}

// refuseLocal is ErrLocalSource for the packages the image installs (not
// leftOut) that lock takes from a path on this machine (localPath), each
// named with its path, or nil for none.
func refuseLocal(lock *pylock, leftOut func(name string) bool) error {
	var local []string
	for i := range lock.Packages {
		if leftOut(manifest.DistName(lock.Packages[i].Name)) {
			continue
		}
		if p := localPath(&lock.Packages[i]); p != "" {
			local = append(local, fmt.Sprintf("%s (%s)", lock.Packages[i].Name, p))
		}
	}
	if len(local) == 0 {
		return nil
	}
	return fmt.Errorf("the image %w: uv.lock takes %s from a path, which the image build has no way to reach. %s",
		ErrLocalSource, strings.Join(local, ", "), localRemedy)
}

// refuseLocalUnlocked is ErrLocalSource for an install without a lock that
// matches pyproject.toml. With no lock it takes [project] dependencies as
// written, and a stale one may name a package from before it moved to a path:
// either way a local package would be looked up by name on the image's index.
func refuseLocalUnlocked(pyproject []byte) error {
	var doc struct {
		Project struct {
			Dependencies []string `toml:"dependencies"`
		} `toml:"project"`
		Tool struct {
			UV map[string]any `toml:"uv"`
		} `toml:"tool"`
	}
	if err := toml.Unmarshal(pyproject, &doc); err != nil {
		return fmt.Errorf("reading pyproject.toml: %w", err)
	}
	return manifest.CheckLocalSources(manifest.WithoutAirflow(doc.Project.Dependencies), doc.Tool.UV, "the image", localRemedy)
}

// pin is name==version, or the bare name for a package with no version.
func pin(name string, pkg *lockedPackage) string {
	if pkg.Version == "" {
		return name
	}
	return name + "==" + pkg.Version
}

// withExtras is name[extra,...], or name for none. A constraint cannot carry
// extras, so only requirement lines take them.
func withExtras(name string, extras []string) string {
	if len(extras) == 0 {
		return name
	}
	return name + "[" + strings.Join(extras, ",") + "]"
}

// withMarker is line limited to the environments marker names, as PEP 508
// writes it; the space before the semicolon keeps it apart from a URL.
func withMarker(line, marker string) string {
	if marker = strings.TrimSpace(marker); marker == "" {
		return line
	}
	return line + " ; " + marker
}

// pinNames are the names lines pin (pinName), as a set.
func pinNames(lines []string) map[string]bool {
	names := map[string]bool{}
	for _, line := range lines {
		if name := pinName(line); name != "" {
			names[name] = true
		}
	}
	return names
}

// pinName is the normalized name a constraints or freeze line pins, or ""
// for a comment, an option or a blank.
func pinName(line string) string {
	line, _, _ = strings.Cut(line, "#")
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "-") {
		return ""
	}
	return manifest.DistName(line)
}

// directRefs are the requirement lines that install pkg from where the lock
// says it comes from, or none when it installs by name: a git commit or a
// URL. A URL carries the lock's hash (withHash), as a fragment rather than a
// --hash option: pip and uv both check a fragment on the file they download,
// and pip would take a --hash on any line as --require-hashes for the whole
// file, which the lines installed by name cannot meet.
func directRefs(pkg *lockedPackage, name string, urls *urlCleaner) []string {
	switch {
	case pkg.VCS != nil:
		v := pkg.VCS
		ref := fmt.Sprintf("%s @ %s+%s@%s", name, v.Type, urls.clean(v.URL), v.CommitID)
		if v.Subdirectory != "" {
			ref += "#subdirectory=" + v.Subdirectory
		}
		return []string{withMarker(ref, pkg.Marker)}
	case pkg.Archive != nil && pkg.Archive.URL != "":
		url := withHash(urls.clean(pkg.Archive.URL), pkg.Archive.Hashes["sha256"])
		return []string{withMarker(name+" @ "+url, pkg.Marker)}
	}
	return nil
}

// hasFiles reports a package the lock recorded a wheel or an sdist of. A
// routed package with none installs by name, as any other.
func hasFiles(pkg *lockedPackage) bool {
	return len(pkg.Wheels) > 0 || pkg.Sdist != nil
}

// fileLinks are the links to every wheel and the sdist the lock recorded of
// pkg, each `url#sha256=…`, for the page a routed install finds them on.
func fileLinks(pkg *lockedPackage, urls *urlCleaner) []string {
	files := make([]*lockedFile, 0, len(pkg.Wheels)+1)
	for i := range pkg.Wheels {
		files = append(files, &pkg.Wheels[i])
	}
	if pkg.Sdist != nil {
		files = append(files, pkg.Sdist)
	}
	links := make([]string, 0, len(files))
	for _, f := range files {
		links = append(links, withHash(urls.clean(f.URL), f.Hashes["sha256"]))
	}
	return links
}

// withHash is url with sha256=sha in its fragment, joined to one it already
// has with &, as pip and uv both read it; url as it is for a sha of "".
func withHash(url, sha string) string {
	switch {
	case sha == "":
		return url
	case strings.Contains(url, "#"):
		return url + "&sha256=" + sha
	default:
		return url + "#sha256=" + sha
	}
}

// urlCleaner leaves a URL's user and password out, and remembers that it did.
type urlCleaner struct {
	stripped bool
}

// clean is raw without the user and password in its authority. An ssh URL's
// user without a password (ssh://git@github.com/…) is kept: it is the account
// ssh logs in as, not a secret, and the clone fails without it. A user on any
// other URL can be a token, so it goes.
func (c *urlCleaner) clean(raw string) string {
	u, err := neturl.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	if _, hasPassword := u.User.Password(); !hasPassword && strings.HasSuffix(u.Scheme, "ssh") {
		return raw
	}
	c.stripped = true
	u.User = nil
	return u.String()
}
