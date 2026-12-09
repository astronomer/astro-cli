package testsession

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/astronomer/astro-cli/config"
)

// stateFile keeps each project's active session per user, outside the project,
// because a session is ephemeral and personal.
const stateFile = "test-sessions.json"

// ProjectSession is the session a project checkout acts on.
type ProjectSession struct {
	SessionId      string `json:"sessionId"`
	OrganizationId string `json:"organizationId"`
	WorkspaceId    string `json:"workspaceId"`
	DeploymentId   string `json:"deploymentId"`
	// ImageDigest is the digest of the image inputs at the last image deploy.
	ImageDigest string `json:"imageDigest,omitempty"`
	// DagsOnly keeps every sync a Dag-only deploy, for environments that cannot take an image deploy.
	DagsOnly bool `json:"dagsOnly,omitempty"`
}

func statePath() string {
	return filepath.Join(config.HomeConfigPath, stateFile)
}

func readState() (map[string]ProjectSession, error) {
	state := map[string]ProjectSession{}
	data, err := os.ReadFile(statePath())
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, err
	}
	return state, nil
}

func writeState(state map[string]ProjectSession) error {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(statePath()), 0o700); err != nil {
		return err
	}
	return os.WriteFile(statePath(), data, 0o600)
}

func projectKey(projectPath string) string {
	if abs, err := filepath.Abs(projectPath); err == nil {
		return abs
	}
	return projectPath
}

// LoadProjectSession returns the project's stored session, if any.
func LoadProjectSession(projectPath string) (*ProjectSession, error) {
	state, err := readState()
	if err != nil {
		return nil, err
	}
	session, ok := state[projectKey(projectPath)]
	if !ok {
		return nil, nil
	}
	return &session, nil
}

// SaveProjectSession stores the project's session.
func SaveProjectSession(projectPath string, session ProjectSession) error {
	state, err := readState()
	if err != nil {
		return err
	}
	state[projectKey(projectPath)] = session
	return writeState(state)
}

// ClearProjectSession forgets the project's session.
func ClearProjectSession(projectPath string) error {
	state, err := readState()
	if err != nil {
		return err
	}
	delete(state, projectKey(projectPath))
	return writeState(state)
}
