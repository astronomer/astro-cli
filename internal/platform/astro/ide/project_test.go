package ide

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func writeFile(t *testing.T, root, relPath, content string) {
	t.Helper()
	full := filepath.Join(root, relPath)
	if err := os.MkdirAll(filepath.Dir(full), DefaultDirPerm); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(full), err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
}

func mustMkdir(t *testing.T, root, relPath string) {
	t.Helper()
	full := filepath.Join(root, relPath)
	if err := os.MkdirAll(full, DefaultDirPerm); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
}

// Per-machine files stay out of an export, under .astro/ and with no
// .gitignore to say so, while the rest of .astro/ still goes.
func TestCreateArchiveLeavesOutPerMachineFiles(t *testing.T) {
	root := t.TempDir()
	kept := []string{
		".astro/config.yaml",
		".astro/memory/notes.md",
		".astro/otto/permissions.json",
		".astro/otto/extensions.json",
		"plugins/my_plugin.py",
	}
	left := []string{
		".airflow/airflow.db",
		".airflow/fernet.key",
		".airflow/standalone_admin_password.txt",
		".airflow/logs/scheduler/latest.log",
		".astro/standalone/airflow.db",
		".astro/standalone/airflow.cfg",
		".astro/worktrees/feature/dags/main.py",
		".astro/config.local.yaml",
		".astro/config.local.lock",
		".astro/otto/permissions.local.json",
		".astro/otto/mcp.json",
		"plugins/fix_local_executor_pickle.py",
	}
	for _, rel := range append(slices.Clone(kept), left...) {
		writeFile(t, root, filepath.FromSlash(rel), "x\n")
	}

	archivePath := filepath.Join(t.TempDir(), "project.tar.gz")
	if _, err := createTarGzArchive(root, archivePath, io.Discard); err != nil {
		t.Fatalf("createTarGzArchive error: %v", err)
	}
	outDir := t.TempDir()
	if _, err := extractAt(t.Context(), archivePath, outDir); err != nil {
		t.Fatalf("extract error: %v", err)
	}

	for _, rel := range kept {
		if _, err := os.Stat(filepath.Join(outDir, filepath.FromSlash(rel))); err != nil {
			t.Errorf("expected %s in the export: %v", rel, err)
		}
	}
	for _, rel := range left {
		if _, err := os.Stat(filepath.Join(outDir, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Errorf("expected %s left out of the export, got err=%v", rel, err)
		}
	}
}

func TestCreateAndExtractArchive_RespectsGitignoreAndAllowlist(t *testing.T) {
	root := t.TempDir()
	// .gitignore patterns: ignore logs, .venv, and all dotfiles by default
	writeFile(t, root, ".gitignore", "*.log\n.venv/\n.*\n")
	mustMkdir(t, root, "include/sql")
	writeFile(t, root, "include/sql/index.sql", "select 1\n")
	mustMkdir(t, root, ".venv/bin")
	writeFile(t, root, ".venv/bin/activate", "#!/bin/sh\n")
	mustMkdir(t, root, ".astro")
	writeFile(t, root, ".astro/config.yaml", "name: test\n")
	writeFile(t, root, ".dockerignore", "*.tmp\n")
	mustMkdir(t, root, ".git")
	writeFile(t, root, ".git/config", "[core]\n\trepositoryformatversion = 0\n")
	mustMkdir(t, root, "dags")
	writeFile(t, root, "dags/.airflowignore", "*.log\n")
	writeFile(t, root, "dags/main.py", "print('hello')\n")
	writeFile(t, root, "Dockerfile", "FROM astrocrpublic.azurecr.io/runtime:3.0-7\n")
	writeFile(t, root, "requirements.txt", "pytest-html\n")
	writeFile(t, root, "packages.txt", "curl\n")
	writeFile(t, root, "debug.log", "ignore me\n")
	writeFile(t, root, ".test", "test\n")

	// Create archive
	archiveDir := t.TempDir()
	archivePath := filepath.Join(archiveDir, "project.tar.gz")
	created, err := createTarGzArchive(root, archivePath, io.Discard)
	if err != nil {
		t.Fatalf("createTarGzArchive error: %v", err)
	}

	// Extract archive
	outDir := t.TempDir()
	extracted, err := extractAt(t.Context(), archivePath, outDir)
	if err != nil {
		t.Fatalf("extractTarGzArchive error: %v", err)
	}
	// The nine files kept, below: what was archived is what was written.
	want := archiveStats{files: 9, bytes: int64(len("select 1\n") + len("name: test\n") + len("*.tmp\n") + len("*.log\n") +
		len("print('hello')\n") + len("FROM astrocrpublic.azurecr.io/runtime:3.0-7\n") + len("pytest-html\n") + len("curl\n") + len("*.log\n.venv/\n.*\n"))}
	if created != want || extracted != want {
		t.Errorf("archived %+v and extracted %+v, want %+v", created, extracted, want)
	}

	// Expect included
	if _, err := os.Stat(filepath.Join(outDir, "dags", "main.py")); err != nil {
		t.Errorf("expected main.py to be extracted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outDir, "Dockerfile")); err != nil {
		t.Errorf("expected Dockerfile to be extracted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outDir, ".gitignore")); err != nil {
		t.Errorf("expected .gitignore to be extracted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outDir, ".dockerignore")); err != nil {
		t.Errorf("expected .dockerignore to be extracted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outDir, ".astro", "config.yaml")); err != nil {
		t.Errorf("expected .astro/config.yaml to be extracted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outDir, "dags", ".airflowignore")); err != nil {
		t.Errorf("expected dags/.airflowignore to be extracted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outDir, "requirements.txt")); err != nil {
		t.Errorf("expected requirements.txt to be extracted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outDir, "packages.txt")); err != nil {
		t.Errorf("expected packages.txt to be extracted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outDir, "include", "sql", "index.sql")); err != nil {
		t.Errorf("expected include/sql/index.sql to be extracted: %v", err)
	}

	// Expect excluded (gitignore or explicit rules)
	if _, err := os.Stat(filepath.Join(outDir, "debug.log")); !os.IsNotExist(err) {
		t.Errorf("expected debug.log to be excluded, got err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(outDir, ".venv", "bin", "activate")); !os.IsNotExist(err) {
		t.Errorf("expected .venv/bin/activate to be excluded, got err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(outDir, ".git", "config")); !os.IsNotExist(err) {
		t.Errorf("expected .git/config to be excluded, got err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(outDir, ".test")); !os.IsNotExist(err) {
		t.Errorf("expected .test to be excluded, got err=%v", err)
	}
}

// The archive names entries with forward slashes on every platform, so an
// export from Windows keeps its folders instead of uploading dags\x.py as
// one top-level file name.
func TestCreateTarGzArchiveUsesForwardSlashNames(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "dags/example.py", "print('hello')\n")
	writeFile(t, root, "include/custom_functions/helpers.py", "x = 1\n")

	archivePath := filepath.Join(t.TempDir(), "project.tar.gz")
	if _, err := createTarGzArchive(root, archivePath, io.Discard); err != nil {
		t.Fatalf("createTarGzArchive error: %v", err)
	}

	f, err := os.Open(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()

	var names []string
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
	}

	for _, want := range []string{"dags", "dags/example.py", "include/custom_functions", "include/custom_functions/helpers.py"} {
		if !slices.Contains(names, want) {
			t.Errorf("expected tar entry %q, got %q", want, names)
		}
	}
}

// An import over a file that is longer than the one imported leaves the
// imported file, not the imported bytes followed by the old file's tail.
func TestExtractReplacesALongerFile(t *testing.T) {
	src := t.TempDir()
	writeFile(t, src, "dags/a.py", "new\n")
	archivePath := filepath.Join(t.TempDir(), "project.tar.gz")
	if _, err := createTarGzArchive(src, archivePath, io.Discard); err != nil {
		t.Fatalf("createTarGzArchive error: %v", err)
	}

	dst := t.TempDir()
	writeFile(t, dst, "dags/a.py", "a much longer old file\n")
	if _, err := extractAt(t.Context(), archivePath, dst); err != nil {
		t.Fatalf("extractTarGzArchive error: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dst, "dags", "a.py"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new\n" {
		t.Errorf("dags/a.py holds %q, want %q", got, "new\n")
	}
}

func TestOpenInBrowser(t *testing.T) {
	prev := openURL
	t.Cleanup(func() { openURL = prev })
	var opened []string
	openURL = func(url string) error {
		opened = append(opened, url)
		return errors.New("no browser")
	}

	var out strings.Builder
	OpenInBrowser("", true, &out)
	if len(opened) != 0 || out.Len() != 0 {
		t.Errorf("a project with no URL opened %v and said %q", opened, out.String())
	}

	OpenInBrowser("https://ide.example/p", true, &out)
	if len(opened) != 1 || opened[0] != "https://ide.example/p" {
		t.Errorf("opened %v", opened)
	}
	if want := "Could not open the browser. Open this link: https://ide.example/p\n"; out.String() != want {
		t.Errorf("said %q, want %q", out.String(), want)
	}

	// Told not to open, it opens nothing and still prints the URL.
	out.Reset()
	OpenInBrowser("https://ide.example/p", false, &out)
	if len(opened) != 1 {
		t.Errorf("opened %v with open false", opened)
	}
	if want := "Open the project at https://ide.example/p\n"; out.String() != want {
		t.Errorf("said %q, want %q", out.String(), want)
	}

	out.Reset()
	openURL = func(string) error { return nil }
	OpenInBrowser("https://ide.example/p", true, &out)
	if want := "Opened the project in your browser: https://ide.example/p\n"; out.String() != want {
		t.Errorf("said %q, want %q", out.String(), want)
	}
}
