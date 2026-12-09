package testsession

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/astronomer/astro-cli/config"
)

func newTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return &Client{HTTP: server.Client(), BaseURL: server.URL, Token: "Bearer token", OrganizationId: "org", WorkspaceId: "ws"}
}

func TestCreateSendsTheCliClientAndPrivateIdentifier(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/organizations/org/workspaces/ws/test-sessions" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("X-Astro-Client-Identifier"); got != "cli" {
			t.Errorf("client identifier = %q, want cli", got)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer token" {
			t.Errorf("authorization = %q", got)
		}
		var body CreateRequest
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Client != clientAstroCli || body.Target != TargetEphemeral || body.Name != "proj" {
			t.Errorf("unexpected body %+v", body)
		}
		_ = json.NewEncoder(w).Encode(Session{Id: "s1", Status: StatusProvisioning})
	})

	session, err := client.Create(CreateRequest{Target: TargetEphemeral, Name: "proj"})
	if err != nil {
		t.Fatal(err)
	}
	if session.Id != "s1" || session.Status != StatusProvisioning {
		t.Errorf("unexpected session %+v", session)
	}
}

func TestErrorsCarryCoresMessageAndStatus(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"message":"Deployment is held by test session s0","statusCode":409}`))
	})

	_, err := client.Create(CreateRequest{Target: TargetExisting, DeploymentId: "d1"})
	if !IsStatus(err, http.StatusConflict) {
		t.Fatalf("err = %v, want a 409", err)
	}
	if err.Error() != "Deployment is held by test session s0" {
		t.Errorf("message = %q", err.Error())
	}
}

func TestErrorsNameTheRequestIdToSearchCoresLogsFor(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Request-Id", "from-header")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message":"Internal server error","statusCode":500,"requestId":"req-123"}`))
	})

	_, err := client.Run("s1", "etl", RunRequest{Type: "ALL"})
	if err == nil || err.Error() != "Internal server error (request id: req-123)" {
		t.Fatalf("err = %v", err)
	}
}

func TestWaitReadyFailsOnAnEndedSession(t *testing.T) {
	pollInterval = 0
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(Session{Id: "s1", Status: StatusEnded, EndReason: "TAKEN_OVER"})
	})

	_, err := WaitReady(client, "s1", 0, &nopWriter{})
	if err == nil || !strings.Contains(err.Error(), "TAKEN_OVER") {
		t.Fatalf("err = %v, want the end reason", err)
	}
}

func TestProjectSessionRoundTrip(t *testing.T) {
	previous := config.HomeConfigPath
	config.HomeConfigPath = t.TempDir()
	t.Cleanup(func() { config.HomeConfigPath = previous })

	project := t.TempDir()
	if err := SaveProjectSession(project, ProjectSession{SessionId: "s1", DeploymentId: "d1"}); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadProjectSession(project)
	if err != nil || loaded == nil || loaded.SessionId != "s1" {
		t.Fatalf("loaded = %+v, %v", loaded, err)
	}
	if err := ClearProjectSession(project); err != nil {
		t.Fatal(err)
	}
	if loaded, _ := LoadProjectSession(project); loaded != nil {
		t.Errorf("session still stored: %+v", loaded)
	}
}

func TestImageDigestChangesWithRequirements(t *testing.T) {
	project := t.TempDir()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(project, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("Dockerfile", "FROM astrocrpublic.azurecr.io/runtime:3.1-1\n")
	write("requirements.txt", "pandas\n")
	before := ImageDigest(project)
	if err := os.MkdirAll(filepath.Join(project, "dags"), 0o700); err != nil {
		t.Fatal(err)
	}
	write("dags/x.py", "")
	if ImageDigest(project) != before {
		t.Error("a Dag change changed the image digest")
	}
	write("requirements.txt", "pandas\nrequests\n")
	if ImageDigest(project) == before {
		t.Error("a requirements change kept the image digest")
	}
	if !IsImageInput(project, filepath.Join(project, "requirements.txt")) || IsImageInput(project, filepath.Join(project, "dags", "x.py")) {
		t.Error("IsImageInput misclassified a path")
	}
}

func TestTasksFlattensGroupsInOrder(t *testing.T) {
	group := "extract"
	dag := &Dag{Structure: &DagStructure{Group: TaskGroup{Children: []TaskChild{
		{Task: &Task{Id: "start"}},
		{TaskGroup: &TaskGroup{Id: &group, Children: []TaskChild{{Task: &Task{Id: "extract.a"}}}}},
	}}}}
	tasks := Tasks(dag)
	if len(tasks) != 2 || tasks[0].Id != "start" || tasks[1].Group != "extract" {
		t.Errorf("tasks = %+v", tasks)
	}
}

type nopWriter struct{}

func (nopWriter) Write(p []byte) (int, error) { return len(p), nil }

func TestNeedsImageOnlyWhenTheProjectAddsToTheBaseImage(t *testing.T) {
	project := t.TempDir()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(project, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("Dockerfile", "# base\nFROM astrocrpublic.azurecr.io/runtime:3.1-1\n")
	write("requirements.txt", "# none yet\n")
	if NeedsImage(project) {
		t.Error("a bare project needs no image")
	}
	write("requirements.txt", "pandas\n")
	if !NeedsImage(project) {
		t.Error("a project with requirements needs an image")
	}
}
