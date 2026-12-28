package manifest

import (
	"errors"
	"fmt"
	"strings"
)

// ErrLocalSource reports a dependency whose [tool.uv.sources] entry is a path
// or a workspace member, for an install that runs somewhere the path is not.
// CheckLocalSources returns it.
var ErrLocalSource = errors.New("cannot install a package from a path on this machine")

// CheckLocalSources is ErrLocalSource, naming each package and its path, when
// one of deps has a local source in uv, a [tool.uv] table as decoded (UV.Raw),
// and nil otherwise. Call it before handing deps, or Requirements, to an
// install that cannot read [tool.uv.sources]: such a dependency would be its
// bare name there, and an index may hold someone else's package of that name.
//
// deps are the requirements the install gets, so a local source for a package
// listed only in a dependency group or optional-dependencies refuses nothing,
// and neither does one for Airflow when the caller leaves it out
// (WithoutAirflow).
//
// installer is what installs them ("MWAA"), and remedy the sentence saying
// what to do instead.
func CheckLocalSources(deps []string, uv map[string]any, installer, remedy string) error {
	sources, _ := uv["sources"].(map[string]any)
	where := map[string]string{}
	for pkg, source := range sources {
		if paths := localPaths(source); len(paths) > 0 {
			where[DistName(pkg)] = fmt.Sprintf("%s (%s)", pkg, strings.Join(paths, ", "))
		}
	}
	var local []string
	for _, dep := range deps {
		name := DistName(dep)
		if at, ok := where[name]; ok {
			local = append(local, at)
			delete(where, name) // name a package listed twice once
		}
	}
	if len(local) == 0 {
		return nil
	}
	return fmt.Errorf("%s %w: [tool.uv.sources] takes %s from a path. %s",
		installer, ErrLocalSource, strings.Join(local, ", "), remedy)
}

// localPaths are the paths a [tool.uv.sources] entry, one table or a list of
// them, takes its package from, with "workspace member" for a workspace's,
// whose path uv finds itself. None when it names only indexes, git and URLs.
//
// One local table in a list is enough, whatever the others name and whatever
// marker, extra or group limits it: a requirement line cannot say which table
// applies, and uv locks the package from the path in each of those cases, so
// an image build refuses it too.
func localPaths(source any) []string {
	tables, ok := source.([]any)
	if !ok {
		tables = []any{source}
	}
	var paths []string
	for _, t := range tables {
		table, _ := t.(map[string]any)
		if path, ok := table["path"].(string); ok {
			paths = append(paths, path)
		} else if member, _ := table["workspace"].(bool); member {
			paths = append(paths, "workspace member")
		}
	}
	return paths
}

// Requirements are [project] dependencies as a requirements file has to state
// them for an install that cannot read [tool.uv.sources]: a generated image's
// requirements.txt, or a check's scratch environment. A dependency whose
// source is a git repository or a URL becomes a PEP 508 direct reference to
// it, the requirement uv itself resolves the source to. Any other dependency
// is unchanged, one with a local source included: CheckLocalSources refuses
// those.
func (m *Manifest) Requirements() []string {
	if len(m.UV.DirectURLs) == 0 {
		return m.Project.Dependencies
	}
	out := make([]string, len(m.Project.Dependencies))
	for i, dep := range m.Project.Dependencies {
		out[i] = directReference(dep, m.UV.DirectURLs)
	}
	return out
}

// directReference writes dep as `name[extras] @ url ; marker`. A version
// specifier is dropped, since a direct reference cannot carry one, and a
// dependency that is already a direct reference is left alone.
func directReference(dep string, urls map[string]string) string {
	address, ok := urls[DistName(dep)]
	if !ok {
		return dep
	}
	head, marker, hasMarker := strings.Cut(dep, ";")
	if strings.Contains(head, "@") {
		return dep
	}
	head = strings.TrimSpace(head)
	end := strings.IndexAny(head, " \t[<>=!~(")
	if end < 0 {
		end = len(head)
	}
	name, rest := head[:end], strings.TrimSpace(head[end:])
	if strings.HasPrefix(rest, "[") {
		if bracket := strings.Index(rest, "]"); bracket >= 0 {
			name += rest[:bracket+1]
		}
	}
	out := name + " @ " + address
	if hasMarker {
		out += " ; " + strings.TrimSpace(marker)
	}
	return out
}

// directURL is the PEP 508 URL a [tool.uv.sources] entry stands for, when it
// names a git repository or a URL. An entry uv limits with a marker, an extra
// or a group applies only to some installs, so it has none, and neither has a
// path or a workspace member, which only exist beside the project.
func directURL(source map[string]any) (string, bool) {
	for _, key := range []string{"marker", "extra", "group"} {
		if _, ok := source[key]; ok {
			return "", false
		}
	}
	subdirectory, _ := source["subdirectory"].(string)
	if repo, ok := source["git"].(string); ok && repo != "" {
		address := repo
		if !strings.HasPrefix(address, "git+") {
			address = "git+" + address
		}
		for _, key := range []string{"rev", "tag", "branch"} {
			if ref, ok := source[key].(string); ok && ref != "" {
				address += "@" + ref
				break
			}
		}
		return withSubdirectory(address, subdirectory), true
	}
	if address, ok := source["url"].(string); ok && address != "" {
		return withSubdirectory(address, subdirectory), true
	}
	return "", false
}

func withSubdirectory(address, subdirectory string) string {
	if subdirectory == "" {
		return address
	}
	return address + "#subdirectory=" + subdirectory
}
