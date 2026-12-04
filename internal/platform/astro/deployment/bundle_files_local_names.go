package deployment

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"golang.org/x/text/unicode/norm"

	astrov1alpha1 "github.com/astronomer/astro-cli/internal/platform/astro/clients/astrov1alpha1"
)

// goosWindows is runtime.GOOS on Windows.
const goosWindows = "windows"

// foldForGOOS is how goos's usual filesystem compares names: as they are on
// Linux; without case or Unicode normal form on macOS (APFS and HFS+ treat a
// name in NFC and the same name in NFD as one file); without case on Windows,
// where trailing dots and spaces of a name are dropped too (NTFS keeps the
// normal form a name is written in). Two names that fold the same are one path
// there. It mirrors foldFor in internal/platform/astro/ide, which an import's
// extraction compares names by.
func foldForGOOS(goos string) func(string) string {
	switch goos {
	case "darwin":
		return func(name string) string { return strings.ToLower(norm.NFD.String(name)) }
	case goosWindows:
		return func(rel string) string {
			parts := strings.Split(strings.ToLower(rel), string(filepath.Separator))
			for i, part := range parts {
				parts[i] = strings.TrimRight(part, ". ")
			}
			return strings.Join(parts, string(filepath.Separator))
		}
	default:
		return func(rel string) string { return rel }
	}
}

// localFold is foldForGOOS for the system the CLI runs on.
func localFold() func(string) string {
	return foldForGOOS(runtime.GOOS)
}

// localNames finds the entries a bundle path names in the local directory a
// download writes to, as its file system compares names.
type localNames struct {
	// root is open on the local directory, or nil when there is none yet.
	root *os.Root
	fold func(string) string
	// entries caches the names in each directory read, by its slash-separated path under root.
	entries map[string][]string
}

func newLocalNames(root *os.Root, fold func(string) string) *localNames {
	return &localNames{root: root, fold: fold, entries: map[string][]string{}}
}

// names lists the entries of the directory at dir under root, none when it is not one.
func (n *localNames) names(dir string) []string {
	if names, found := n.entries[dir]; found {
		return names
	}
	var names []string
	if n.root != nil {
		if handle, err := n.root.Open(filepath.FromSlash(dir)); err == nil {
			entries, readErr := handle.ReadDir(-1)
			handle.Close()
			if readErr == nil {
				for _, entry := range entries {
					names = append(names, entry.Name())
				}
				slices.Sort(names)
			}
		}
	}
	n.entries[dir] = names
	return names
}

// resolveAll returns relPath, slash-separated, in every spelling it has on
// disk: each segment as the entries it names are spelled, so a bundle path .ENV
// is .env where one exists and the file system ignores case. Where several
// entries fold to one segment (a case-sensitive volume can hold .env and .ENV)
// each is a spelling. A segment no entry matches, and those after it, stay as
// they are, for nothing there exists to be written over.
func (n *localNames) resolveAll(relPath string) []string {
	type branch struct {
		spelled []string
		dir     string
	}
	segments := strings.Split(relPath, "/")
	branches := []branch{{dir: "."}}
	var done []string
	for i, segment := range segments {
		var next []branch
		for _, b := range branches {
			matched := false
			for _, name := range n.names(b.dir) {
				if name == segment || n.fold(name) == n.fold(segment) {
					matched = true
					next = append(next, branch{spelled: append(slices.Clone(b.spelled), name), dir: path.Join(b.dir, name)})
				}
			}
			if !matched {
				done = append(done, strings.Join(append(slices.Clone(b.spelled), segments[i:]...), "/"))
			}
		}
		branches = next
	}
	for _, b := range branches {
		done = append(done, strings.Join(b.spelled, "/"))
	}
	return done
}

// excludedOnDisk reports whether the filter excludes the file at relPath under
// localDir, or a directory above it, which relPath must be spelled as on disk
// (see resolveAll): what a walk of localDir would have skipped.
func (f *localFileFilter) excludedOnDisk(localDir, relPath string) bool {
	if f.excluded(relPath) {
		return true
	}
	for dir := path.Dir(relPath); dir != "."; dir = path.Dir(dir) {
		if f.skipDir(filepath.Join(localDir, filepath.FromSlash(dir)), dir) {
			return true
		}
	}
	return false
}

// dropExcludedTransfers removes from plan each added or updated path whose
// local file, as it is named on disk, the filter excludes, so a download never
// writes over a file the sync leaves out, whatever case the bundle spells it
// in. It returns how many it dropped.
func dropExcludedTransfers(plan *bundleSyncPlan, names *localNames, localDir string, filter *localFileFilter) int {
	dropped := 0
	keep := func(paths []string) []string {
		return slices.DeleteFunc(paths, func(relPath string) bool {
			// Any spelling that is excluded keeps the path out, so a volume that holds two names a bundle path folds to cannot be written over through the other.
			if !slices.ContainsFunc(names.resolveAll(relPath), func(onDisk string) bool {
				return filter.excludedOnDisk(localDir, onDisk)
			}) {
				return false
			}
			dropped++
			return true
		})
	}
	plan.added = keep(plan.added)
	plan.updated = keep(plan.updated)
	return dropped
}

// checkListedPaths refuses a bundle listing that holds a path no local file
// can be made for. It is deliberately narrower than the characters an upload
// may use (bundlePathFault), because a bundle may already hold other ones.
func checkListedPaths(listing *astrov1alpha1.BundleFileList, goos string) error {
	for _, file := range listing.Files {
		if fault := listedPathFault(file.Path, goos); fault != "" {
			return fmt.Errorf("the bundle lists the path %q, which cannot be synced to a local directory: it %s", file.Path, fault)
		}
	}
	return nil
}

// listedPathFault says why a path in a bundle listing cannot name a local file
// on goos, or returns "". An empty, "." or ".." segment, a leading slash and a
// NUL are refused everywhere; a backslash and a colon only on Windows, where
// they separate or qualify a path, since other systems hold names with them.
func listedPathFault(p, goos string) string {
	switch {
	case strings.HasPrefix(p, "/"):
		return "begins with '/'"
	case strings.ContainsRune(p, 0):
		return "holds a NUL character"
	case goos == goosWindows && strings.ContainsRune(p, '\\'):
		return "holds a backslash"
	case goos == goosWindows && strings.ContainsRune(p, ':'):
		return "holds a colon"
	}
	for _, segment := range strings.Split(p, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return fmt.Sprintf("holds a %q segment", segment)
		}
	}
	return ""
}
