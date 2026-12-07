package deployment

import (
	"bytes"
	httpContext "context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/stretchr/testify/mock"

	astrov1alpha1 "github.com/astronomer/astro-cli/internal/platform/astro/clients/astrov1alpha1"
	astrov1alpha1_mocks "github.com/astronomer/astro-cli/internal/platform/astro/clients/astrov1alpha1/mocks"
	testUtil "github.com/astronomer/astro-cli/pkg/testing"
)

// ignoresCase reports whether the file system under dir treats names that differ only in case as one.
func ignoresCase(s *Suite, dir string) bool {
	s.NoError(os.WriteFile(filepath.Join(dir, "case-probe"), nil, 0o600))
	_, err := os.Stat(filepath.Join(dir, "CASE-PROBE"))
	return err == nil
}

// mockRawListing mocks the recursive listing of dags as holding files at exactly these paths.
func mockRawListing(mockV1Alpha1Client *astrov1alpha1_mocks.ClientWithResponsesInterface, paths []string) {
	listed := []astrov1alpha1.BundleFile{}
	for _, p := range paths {
		listed = append(listed, astrov1alpha1.BundleFile{Path: p, Digest: testDigest("remote"), Size: 6})
	}
	mockV1Alpha1Client.On("ListBundleFilesWithResponse", mock.Anything, mock.Anything, mock.Anything, "bundle-1", mock.Anything).Return(&astrov1alpha1.ListBundleFilesResponse{
		HTTPResponse: &http.Response{StatusCode: http.StatusOK},
		JSON200:      &astrov1alpha1.BundleFileList{Path: "dags", Directories: []string{}, Files: listed, Version: new("v1")},
	}, nil).Once()
}

func (s *Suite) TestSyncFromBundleLeavesIgnoredFilesAlone() {
	testUtil.InitTestConfig(testUtil.LocalPlatform)

	s.Run("keeps .env and .git whatever case the bundle spells them in", func() {
		toDir := s.T().TempDir()
		if !ignoresCase(s, s.T().TempDir()) {
			s.T().Skip("this file system is case-sensitive")
		}
		writeLocalFiles(s, toDir, map[string]string{".env": "secret", ".git/config": "gitconfig"})
		remote := map[string]string{".ENV": "remote", ".GIT/hooks/x": "remote", "ok.py": "ok"}
		mockV1Alpha1Client := s.mockBundleLookup()
		mockSyncListing(mockV1Alpha1Client, "", remote)
		mockStreamClient := s.streamClient()
		mockStreamClient.On("ReadBundleDirectory", mock.Anything, mock.Anything, mock.Anything, "bundle-1", mock.Anything).Return(streamedResponse(http.StatusOK, bundleDirectoryArchive(s, remote)), nil).Once()
		out := &bytes.Buffer{}

		err := SyncBundleFiles(httpContext.Background(), "my-files:dags", toDir, &BundleSyncOptions{Yes: true}, ws, testBundleDeploymentID, bundleOut(out), mockV1Client, mockV1Alpha1Client, mockStreamClient)
		s.NoError(err)
		content, err := os.ReadFile(filepath.Join(toDir, ".env"))
		s.NoError(err)
		s.Equal("secret", string(content))
		s.NoDirExists(filepath.Join(toDir, ".git", "hooks"))
		s.FileExists(filepath.Join(toDir, ".git", "config"))
		s.FileExists(filepath.Join(toDir, "ok.py"))
		s.Contains(out.String(), "1 added, 0 updated, 0 deleted")
		s.NotContains(out.String(), ".ENV")
		s.Contains(out.String(), "Skipped 4 paths")
	})
}

func (s *Suite) TestDropExcludedTransfers() {
	lower := strings.ToLower

	newDir := func() (string, *os.Root, *localFileFilter) {
		dir := s.T().TempDir()
		writeLocalFiles(s, dir, map[string]string{".env": "secret", ".git/config": "c", "lib/pyvenv.cfg": "venv", "src/keep.py": "k"})
		filter, err := newLocalFileFilter(dir, BundleFilterOptions{})
		s.Require().NoError(err)
		return dir, openTestRoot(s, dir), filter
	}

	s.Run("drops a transfer that is an excluded file or sits in an excluded directory once spelled as on disk", func() {
		dir, root, filter := newDir()
		plan := &bundleSyncPlan{
			added:   []string{".ENV", ".GIT/hooks/x", "LIB/mod.py", "Src/new.py", "ok.py"},
			updated: []string{"SRC/KEEP.py", ".Env"},
		}

		dropped := dropExcludedTransfers(plan, newLocalNames(root, lower), dir, filter)
		s.Equal(4, dropped)
		s.Equal([]string{"Src/new.py", "ok.py"}, plan.added)
		s.Equal([]string{"SRC/KEEP.py"}, plan.updated)
	})

	s.Run("keeps every transfer where names are compared as they are spelled", func() {
		dir, root, filter := newDir()
		plan := &bundleSyncPlan{added: []string{".ENV", ".GIT/hooks/x"}}

		dropped := dropExcludedTransfers(plan, newLocalNames(root, foldForGOOS("linux")), dir, filter)
		s.Equal(0, dropped)
		s.Len(plan.added, 2)
	})

	s.Run("drops a transfer into a directory that holds a virtualenv, spelled as it is", func() {
		dir, root, filter := newDir()
		plan := &bundleSyncPlan{added: []string{"lib/mod.py"}}

		s.Equal(1, dropExcludedTransfers(plan, newLocalNames(root, foldForGOOS("linux")), dir, filter))
		s.Empty(plan.added)
	})

	s.Run("resolves each segment, with Windows ignoring trailing dots and spaces", func() {
		_, root, _ := newDir()
		windows := newLocalNames(root, foldForGOOS("windows"))
		s.Equal([]string{".env"}, windows.resolveAll(".ENV."))
		s.Equal([]string{"lib/pyvenv.cfg"}, windows.resolveAll("LIB /PYVENV.cfg"))
		s.Equal([]string{"src/new/deep.py"}, windows.resolveAll("SRC/new/deep.py"), "nothing exists below src/new")
		s.Equal([]string{"missing/.ENV"}, windows.resolveAll("missing/.ENV"), "nothing exists below a missing directory")
		s.Equal([]string{".ENV"}, newLocalNames(nil, lower).resolveAll(".ENV"), "no local directory yet")
	})

	s.Run("drops a transfer when any entry that folds to its name is excluded", func() {
		dir := s.T().TempDir()
		// The fold ignores a trailing underscore, so two entries fold together on any file system, as .env and .ENV do on a case-sensitive volume.
		fold := func(name string) string { return strings.TrimRight(name, "_") }
		writeLocalFiles(s, dir, map[string]string{"config_": "plain", "config": "plain", ".env_": "x", ".env": "secret", "dir/f": "f"})
		filter, err := newLocalFileFilter(dir, BundleFilterOptions{Excludes: []string{"/config_"}})
		s.Require().NoError(err)
		names := newLocalNames(openTestRoot(s, dir), fold)

		s.ElementsMatch([]string{".env", ".env_"}, names.resolveAll(".env__"))
		plan := &bundleSyncPlan{added: []string{".env_", "config", "dir/new.py"}}
		s.Equal(2, dropExcludedTransfers(plan, names, dir, filter), "an entry that is excluded decides, wherever it sorts")
		s.Equal([]string{"dir/new.py"}, plan.added)
	})
}

func (s *Suite) TestDropExcludedTransfersIgnoresUnicodeNormalFormOnDarwin() {
	const nfc, nfd = "caf\u00e9", "cafe\u0301"
	s.NotEqual(nfc, nfd)

	dir := s.T().TempDir()
	writeLocalFiles(s, dir, map[string]string{nfc + "/x": "local", "keep.py": "k"})
	filter, err := newLocalFileFilter(dir, BundleFilterOptions{Excludes: []string{nfc + "/"}})
	s.Require().NoError(err)
	root := openTestRoot(s, dir)

	darwin := newLocalNames(root, foldForGOOS("darwin"))
	s.Equal([]string{nfc + "/x"}, darwin.resolveAll(nfd+"/x"), "the bundle's NFD spelling is the local NFC entry")
	plan := &bundleSyncPlan{added: []string{nfd + "/x", "keep.py"}, updated: []string{nfd + "/y"}}
	s.Equal(2, dropExcludedTransfers(plan, darwin, dir, filter))
	s.Equal([]string{"keep.py"}, plan.added)
	s.Empty(plan.updated)

	linux := newLocalNames(root, foldForGOOS("linux"))
	s.Equal([]string{nfd + "/x"}, linux.resolveAll(nfd+"/x"), "a case- and form-sensitive volume holds two different names")
}

func (s *Suite) TestSyncFromBundleRefusesUnusableListedPaths() {
	testUtil.InitTestConfig(testUtil.LocalPlatform)

	// The paths refused on every system; a colon and a backslash are refused only on Windows (TestListedPathFault).
	for _, listed := range []string{"./credentials.json", "a/../x", "/abs", "a//b", "a\x00b"} {
		s.Run("refuses "+listed, func() {
			toDir := s.T().TempDir()
			writeLocalFiles(s, toDir, map[string]string{"keep.py": "keep"})
			mockV1Alpha1Client := s.mockBundleLookup()
			mockRawListing(mockV1Alpha1Client, []string{"dags/ok.py", listed})

			// A download that gets past the check fails here, instead of waiting on a stream nothing answers.
			mockStreamClient := s.streamClient()
			mockStreamClient.On("ReadBundleDirectory", mock.Anything, mock.Anything, mock.Anything, "bundle-1", mock.Anything).Return(streamedResponse(http.StatusInternalServerError, []byte(`{"message":"not refused"}`)), nil).Maybe()

			err := SyncBundleFiles(httpContext.Background(), "my-files:dags", toDir, &BundleSyncOptions{Yes: true}, ws, testBundleDeploymentID, bundleOut(&bytes.Buffer{}), mockV1Client, mockV1Alpha1Client, mockStreamClient)
			s.ErrorContains(err, "the bundle lists the path "+fmt.Sprintf("%q", listed)+", which cannot be synced to a local directory")
			s.FileExists(filepath.Join(toDir, "keep.py"))
			s.NoFileExists(filepath.Join(toDir, "ok.py"))
		})
	}
}

func (s *Suite) TestListedPathFault() {
	for _, tc := range []struct {
		path, goos string
		refused    bool
	}{
		{"dags/report:2024.csv", "linux", false},
		{"dags/report:2024.csv", "darwin", false},
		{"dags/report:2024.csv", "windows", true},
		{`dags/a\b.py`, "linux", false},
		{`dags/a\b.py`, "windows", true},
		{"./a.py", "linux", true},
		{"a/../b.py", "darwin", true},
		{"/abs", "linux", true},
		{"a//b", "linux", true},
		{"a\x00b", "linux", true},
		{"", "linux", true},
		{"dags/ok.py", "windows", false},
	} {
		s.Equal(tc.refused, listedPathFault(tc.path, tc.goos) != "", "%q on %s", tc.path, tc.goos)
	}
}

func (s *Suite) TestLocalAccessStaysInsideTheSyncDirectory() {
	symlinks := func(dir string) {
		probe := filepath.Join(dir, "probe-link")
		if err := os.Symlink(dir, probe); err != nil {
			s.T().Skip("symbolic links are not available: " + err.Error())
		}
		s.NoError(os.Remove(probe))
	}

	s.Run("removeLocalFile leaves a directory outside alone when a parent became a link to it", func() {
		dir, outside := s.T().TempDir(), s.T().TempDir()
		symlinks(dir)
		writeLocalFiles(s, outside, map[string]string{"file.py": "outside"})
		s.NoError(os.Symlink(outside, filepath.Join(dir, "sub")))

		err := removeLocalFile(openTestRoot(s, dir), "sub/file.py")
		s.Error(err)
		s.FileExists(filepath.Join(outside, "file.py"))
		s.DirExists(outside)
	})

	s.Run("removeLocalFile removes a file and the parents it empties", func() {
		dir := s.T().TempDir()
		writeLocalFiles(s, dir, map[string]string{"a/b/c.py": "c", "a/d.py": "d"})
		root := openTestRoot(s, dir)

		s.NoError(removeLocalFile(root, "a/b/c.py"))
		s.NoDirExists(filepath.Join(dir, "a", "b"))
		s.FileExists(filepath.Join(dir, "a", "d.py"))
	})

	s.Run("localDigests and packBundleDirectory refuse a file that became a link after the scan", func() {
		dir, outside := s.T().TempDir(), s.T().TempDir()
		symlinks(dir)
		writeLocalFiles(s, dir, map[string]string{"a.py": "a"})
		writeLocalFiles(s, outside, map[string]string{"secret.txt": "outside"})
		root := openTestRoot(s, dir)
		s.Require().NoError(os.Remove(filepath.Join(dir, "a.py")))
		s.Require().NoError(os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(dir, "a.py")))

		_, err := localDigests(root, []string{"a.py"})
		s.ErrorContains(err, "is not a regular file")

		var archive bytes.Buffer
		err = packBundleDirectory(httpContext.Background(), &archive, root, &bundleSyncPlan{added: []string{"a.py"}})
		s.ErrorContains(err, "failed to read a.py")
		s.NotContains(archive.String(), "outside")
	})

	s.Run("localDigests and packBundleDirectory refuse a file swapped for a link to another file in the directory", func() {
		dir := s.T().TempDir()
		symlinks(dir)
		writeLocalFiles(s, dir, map[string]string{"a.py": "a", "b.py": "b"})
		root := openTestRoot(s, dir)
		s.Require().NoError(os.Remove(filepath.Join(dir, "a.py")))
		s.Require().NoError(os.Symlink("b.py", filepath.Join(dir, "a.py")))

		_, err := localDigests(root, []string{"a.py"})
		s.ErrorContains(err, "is not a regular file")
	})

	s.Run("a file swapped for a link to another file in the directory between the scan and the open is refused", func() {
		dir := s.T().TempDir()
		symlinks(dir)
		writeLocalFiles(s, dir, map[string]string{"a.py": "a", "b.py": "b"})
		root := openTestRoot(s, dir)
		scanned, err := root.Lstat("a.py")
		s.Require().NoError(err)
		s.Require().NoError(os.Remove(filepath.Join(dir, "a.py")))
		s.Require().NoError(os.Symlink("b.py", filepath.Join(dir, "a.py")))

		_, _, err = openScanned(root, "a.py", scanned)
		s.ErrorContains(err, "is not a regular file")
		file, _, err := openScanned(root, "b.py", mustLstat(s, root, "b.py"))
		s.Require().NoError(err)
		s.NoError(file.Close())
	})

	s.Run("localDigests refuses a directory where a file was", func() {
		dir := s.T().TempDir()
		writeLocalFiles(s, dir, map[string]string{"a.py/inner": "x"})

		_, err := localDigests(openTestRoot(s, dir), []string{"a.py"})
		s.ErrorContains(err, "is not a regular file")
	})
}

func mustLstat(s *Suite, root *os.Root, name string) os.FileInfo {
	info, err := root.Lstat(name)
	s.Require().NoError(err)
	return info
}
