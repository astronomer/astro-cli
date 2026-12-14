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
	// legacyStandaloneDir is where this engine kept AIRFLOW_HOME before it
	// moved to StandaloneDir. A start moves it (prepareHome) and a reset
	// removes it (Clean).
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

// prepareHome makes airflowHome ready for a start. A project still holding its
// history at the old location has it moved, when the home is the default one
// and nothing is there yet; a plan that relocates the home is left alone, since
// its builder chose the place. The note goes out as one system line, so the
// move is said once, by the start that makes it.
func prepareHome(projectPath, airflowHome string, defaultHome bool, cb rt.Callbacks, now func() time.Time) error {
	if defaultHome {
		if err := moveLegacyHome(projectPath, airflowHome, cb, now); err != nil {
			return err
		}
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

// moveLegacyHome renames the old home to the new one. Both present means the
// new one is already in use, by this engine or by a script's run, and neither
// is merged into the other: the old one stays, named in a note, until a reset
// or the user removes it.
func moveLegacyHome(projectPath, airflowHome string, cb rt.Callbacks, now func() time.Time) error {
	legacy := filepath.Join(projectPath, legacyStandaloneDir)
	if _, err := os.Stat(legacy); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	note := func(text string) {
		if cb.OnLine != nil {
			cb.OnLine(rt.LogLine{Component: "system", Time: now(), Text: text})
		}
	}
	if _, err := os.Stat(airflowHome); err == nil {
		note(fmt.Sprintf("this project's local Airflow history is in %s; the older one in %s is no longer used, and astro local reset removes it",
			airflowrt.StandaloneDir, legacyStandaloneDir))
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(legacy, airflowHome); err != nil {
		return fmt.Errorf("moving %s to %s: %w", legacy, airflowHome, err)
	}
	if err := repointAirflowCfg(filepath.Join(airflowHome, "airflow.cfg"), legacyPaths(legacy), airflowHome); err != nil {
		// Put the home back: a moved home whose airflow.cfg still names the old
		// path would have the next start, finding nothing to move, open an empty
		// database there. Back in place, the next start tries the whole move again.
		if rerr := os.Rename(airflowHome, legacy); rerr != nil {
			return fmt.Errorf("updating the moved airflow.cfg: %w; moving %s back to %s also failed: %w", err, airflowHome, legacy, rerr)
		}
		return fmt.Errorf("updating the moved airflow.cfg: %w", err)
	}
	note(fmt.Sprintf("moved this project's local Airflow history from %s to %s, where Airflow's own local runs keep it",
		legacyStandaloneDir, airflowrt.StandaloneDir))
	return nil
}

// legacyPaths is every spelling of the old home an airflow.cfg may hold: the
// path as the project names it and, when a symlink lies on the way, the path
// it resolves to, which is what Airflow saw if it was started from there.
func legacyPaths(legacy string) []string {
	paths := []string{legacy}
	if parent, err := filepath.EvalSymlinks(filepath.Dir(legacy)); err == nil {
		if resolved := filepath.Join(parent, filepath.Base(legacy)); resolved != legacy {
			paths = append(paths, resolved)
		}
	}
	return paths
}

// repointAirflowCfg rewrites the absolute paths Airflow wrote into the
// airflow.cfg it generated in the old home (the database, the log folders, the
// simple auth manager's passwords file) to the new home, so the moved history
// is the one Airflow opens rather than an empty database at the old path. A
// missing airflow.cfg is nothing to do.
func repointAirflowCfg(cfg string, oldHomes []string, newHome string) error {
	data, err := os.ReadFile(cfg)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	updated := string(data)
	for _, old := range oldHomes {
		updated = repointPath(updated, old, newHome)
	}
	if updated == string(data) {
		return nil
	}
	info, err := os.Stat(cfg)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(cfg), ".airflow-cfg-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) //nolint:errcheck // gone after the rename; this covers a failure before it
	if _, err := tmp.WriteString(updated); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), info.Mode().Perm()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), cfg)
}

// repointPath replaces old with newHome in text wherever old is the whole of a
// path or a directory in it: followed by a separator, the end of a line or the
// end of the text, never where it is the prefix of a longer name.
func repointPath(text, old, newHome string) string {
	var b strings.Builder
	for {
		i := strings.Index(text, old)
		if i < 0 {
			b.WriteString(text)
			return b.String()
		}
		rest := text[i+len(old):]
		b.WriteString(text[:i])
		if rest == "" || strings.ContainsRune("/\r\n \t", rune(rest[0])) {
			b.WriteString(newHome)
		} else {
			b.WriteString(old)
		}
		text = rest
	}
}

// fernetEnv gap-fills the Fernet key from the home's fernetKeyFile, creating
// the file when it is missing. A key the shell, the project's .env or the plan
// already set passes through, as any other value does.
//
// The key is set rather than left to airflow.cfg because Airflow's local runs
// read it from fernetKeyFile and pass it the same way: an Airflow generating
// its own key into airflow.cfg would encrypt rows a script's run cannot read.
// A home that already has an airflow.cfg key, from a start before this file
// existed, seeds the file with that key, so the rows already there stay
// readable.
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
