//go:build !windows

package localstandalone

import (
	"bufio"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/astronomer/astro-cli/pkg/airflowrt"
	"github.com/astronomer/astro-cli/pkg/localrt/rt"
)

// The project's AIRFLOW_HOME is .airflow/ (airflowrt.StandaloneDir), the folder
// Airflow's own local runs keep a project's history in: `uv run pipeline.py`,
// `airflow run` and `airflow standalone --project` read and write the same
// database there, so a run started from a script shows up in the Airflow this
// engine serves and the other way round. Sharing the folder means agreeing on
// what is in it, and the two things that have to agree are the database, which
// is a path, and the key its connections and variables are encrypted with,
// which is fernetKeyFile.

const (
	// legacyStandaloneDir is where this engine, and 1.x before it, kept
	// AIRFLOW_HOME before it moved to StandaloneDir. A start names it if it is
	// still there (prepareHome) and a reset removes it (Clean).
	legacyStandaloneDir = airflowrt.LegacyStandaloneDir
	// fernetKeyFile holds the project's Fernet key inside AIRFLOW_HOME, where
	// Airflow's local runs keep it, so a connection saved through this engine's
	// Airflow is readable by a script's run and the other way round.
	fernetKeyFile = "fernet.key"
	// homeGitignore keeps the whole home out of git whatever the project's
	// own .gitignore says, as Airflow's local runs do for the folder they
	// create: a project whose .gitignore predates the move still never commits
	// a database or a key.
	homeGitignore = ".gitignore"
	fernetKeyEnv  = "AIRFLOW__CORE__FERNET_KEY"
	// fernetKeyBytes is the key size Fernet takes: 32 bytes, URL-safe base64.
	fernetKeyBytes = 32
)

// prepareHome makes airflowHome ready for a start, and names the old home in a
// system line while it is still there.
//
// The old home is not moved. Airflow writes absolute paths into the airflow.cfg
// it generates, so a moved home needs its config rewritten as well, and that is
// a lot to carry for a one-time move of local development history. A start
// begins a fresh history in the new home instead and says where the old one is,
// until the user deletes it or a reset removes it.
func prepareHome(projectPath, airflowHome string, cb rt.Callbacks, now func() time.Time) error {
	legacy := filepath.Join(projectPath, legacyStandaloneDir)
	if _, err := os.Stat(legacy); err == nil && cb.OnLine != nil {
		cb.OnLine(rt.LogLine{Component: "system", Time: now(), Text: fmt.Sprintf(
			"local Airflow history from an earlier CLI is in %s and is no longer used; this project's history is now kept in %s. Delete %s, or astro local reset removes it with the rest",
			legacyStandaloneDir, airflowrt.StandaloneDir, legacyStandaloneDir)})
	}
	if err := os.MkdirAll(airflowHome, airflowrt.DirPermissions); err != nil {
		return fmt.Errorf("creating %s: %w", airflowHome, err)
	}
	ignore := filepath.Join(airflowHome, homeGitignore)
	if _, err := os.Stat(ignore); errors.Is(err, os.ErrNotExist) {
		// Best effort: the project's own .gitignore covers the folder too, and a
		// start that cannot write this file has nothing worse to report.
		_ = os.WriteFile(ignore, []byte("*\n"), airflowrt.FilePermissions) //nolint:errcheck // see above
	}
	return nil
}

// fernetEnv gap-fills the Fernet key from the home's fernetKeyFile, creating
// the file when it is missing. A key the shell, the project's .env or the plan
// already set passes through, as any other value does.
//
// The key is set rather than left to airflow.cfg because Airflow's local runs
// read it from fernetKeyFile and pass it the same way: an Airflow generating
// its own key into airflow.cfg would encrypt rows a script's run cannot read.
// A home that already has an airflow.cfg key, written by an Airflow command run
// before the first start, seeds the file with that key, so the rows already
// there stay readable.
//
// A home that does not exist yet is left alone: a command run before any start
// gets no key, Airflow writes one into airflow.cfg if it needs one, and the
// first start seeds the file from it. When the file cannot be read or written,
// the env is returned unchanged and Airflow falls back to airflow.cfg, which is
// what every start did before.
func fernetEnv(env []string, airflowHome string) []string {
	if hasKey(env, fernetKeyEnv) {
		return env
	}
	if _, err := os.Stat(airflowHome); err != nil {
		return env
	}
	key, err := projectFernetKey(airflowHome)
	if err != nil || key == "" {
		return env
	}
	return append(env, fernetKeyEnv+"="+key)
}

// projectFernetKey returns the key in airflowHome's fernetKeyFile, creating the
// file first if it is missing. An empty file, left by a write that never
// finished, is replaced: it holds no key anything could have encrypted with.
func projectFernetKey(airflowHome string) (string, error) {
	path := filepath.Join(airflowHome, fernetKeyFile)
	key, err := readKeyFile(path)
	switch {
	case err == nil && key != "":
		return key, nil
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return "", err
	}
	replace := err == nil
	key = airflowCfgFernetKey(filepath.Join(airflowHome, "airflow.cfg"))
	if key == "" {
		b := make([]byte, fernetKeyBytes)
		if _, err := rand.Read(b); err != nil {
			return "", err
		}
		key = base64.URLEncoding.EncodeToString(b)
	}
	if err := createKeyFile(path, key, replace); err != nil {
		return "", err
	}
	// Read back rather than returning key: a concurrent first run may have
	// created the file first, and its key is the one that stands.
	return readKeyFile(path)
}

func readKeyFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

// createKeyFile writes key to path only if path does not exist, owner-only, so
// two first runs at once agree on one key: each writes a temporary file and
// links it into place, and the link of the second fails on the first's file.
// On a filesystem without hard links it creates the file exclusively instead,
// which keeps the agreement but can leave an empty file behind a crash, which
// projectFernetKey replaces. With replace, the existing (empty) file is
// overwritten by renaming the temporary file over it.
func createKeyFile(path, key string, replace bool) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".fernet-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) //nolint:errcheck // the temporary file's name is all it was for
	if _, err := tmp.WriteString(key); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if replace {
		return os.Rename(tmp.Name(), path)
	}
	if err := os.Link(tmp.Name(), path); err == nil || errors.Is(err, os.ErrExist) {
		return nil
	}
	return createKeyFileExclusive(path, key)
}

// createKeyFileExclusive is createKeyFile for a filesystem that refuses hard
// links: O_EXCL makes the first writer the one whose key stands.
func createKeyFileExclusive(path, key string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, secretFilePerm)
	if errors.Is(err, os.ErrExist) {
		return nil
	} else if err != nil {
		return err
	}
	if _, err := f.WriteString(key); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// airflowCfgFernetKey reads [core] fernet_key from an airflow.cfg, "" when the
// file, the section or the value is missing. Airflow writes the file in plain
// INI form, one "key = value" a line, which is all this reads.
func airflowCfgFernetKey(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	section := ""
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			continue
		}
		if section != "core" {
			continue
		}
		name, value, ok := strings.Cut(line, "=")
		if ok && strings.EqualFold(strings.TrimSpace(name), "fernet_key") {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
