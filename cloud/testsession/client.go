// Package testsession calls Core's test-session API: a test session pairs a
// local project with an ephemeral or existing Deployment and runs its tasks there.
package testsession

import (
	"bytes"
	httpContext "context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"time"

	"github.com/astronomer/astro-cli/context"
	"github.com/astronomer/astro-cli/version"
)

const (
	TargetEphemeral = "EPHEMERAL"
	TargetExisting  = "EXISTING"

	StatusProvisioning = "PROVISIONING"
	StatusReady        = "READY"
	StatusEnded        = "ENDED"

	clientAstroCli = "ASTRO_CLI"
)

type Session struct {
	Id             string     `json:"id"`
	OrganizationId string     `json:"organizationId"`
	WorkspaceId    string     `json:"workspaceId"`
	DeploymentId   string     `json:"deploymentId"`
	Target         string     `json:"target"`
	Name           string     `json:"name,omitempty"`
	Client         string     `json:"client"`
	Status         string     `json:"status"`
	EndReason      string     `json:"endReason,omitempty"`
	CreatedAt      time.Time  `json:"createdAt"`
	LastActiveAt   *time.Time `json:"lastActiveAt,omitempty"`
	ExpiresAt      *time.Time `json:"expiresAt,omitempty"`
	EndedAt        *time.Time `json:"endedAt,omitempty"`
}

type CreateRequest struct {
	Target         string `json:"target"`
	DeploymentId   string `json:"deploymentId,omitempty"`
	Name           string `json:"name,omitempty"`
	Client         string `json:"client"`
	TakeOver       bool   `json:"takeOver,omitempty"`
	RuntimeVersion string `json:"runtimeVersion,omitempty"`
}

type ImportError struct {
	Timestamp  time.Time `json:"timestamp"`
	Filename   string    `json:"filename"`
	StackTrace string    `json:"stackTrace"`
}

type ImportErrors struct {
	ImportErrors []ImportError `json:"importErrors"`
	IsTruncated  bool          `json:"isTruncated"`
}

type Dag struct {
	DagId     string        `json:"dagId"`
	IsPaused  bool          `json:"isPaused"`
	State     string        `json:"state,omitempty"`
	Structure *DagStructure `json:"structure,omitempty"`
}

type Dags struct {
	Dags       []Dag   `json:"dags"`
	NextCursor *string `json:"nextCursor,omitempty"`
	TotalCount int     `json:"totalCount"`
}

type DagStructure struct {
	Group TaskGroup `json:"group"`
}

type TaskGroup struct {
	Id       *string     `json:"id"`
	Label    *string     `json:"label"`
	Children []TaskChild `json:"children"`
}

type TaskChild struct {
	Task      *Task      `json:"task,omitempty"`
	TaskGroup *TaskGroup `json:"taskGroup,omitempty"`
}

type Task struct {
	Id        string         `json:"id"`
	Operator  string         `json:"operator"`
	State     *string        `json:"state,omitempty"`
	Instances []TaskInstance `json:"instances,omitempty"`
}

type TaskInstance struct {
	MapIndex int32  `json:"mapIndex"`
	State    string `json:"state"`
}

type RunRequest struct {
	Type        string `json:"type"`
	TaskId      string `json:"taskId,omitempty"`
	TaskGroupId string `json:"taskGroupId,omitempty"`
}

type RunResponse struct {
	DagRunId string `json:"dagRunId"`
}

type LogEntry struct {
	Timestamp time.Time `json:"timestamp"`
	LogLevel  string    `json:"logLevel"`
	Message   string    `json:"message"`
}

type Logs struct {
	TaskId            string     `json:"taskId"`
	LogEntries        []LogEntry `json:"logEntries"`
	ContinuationToken string     `json:"continuationToken,omitempty"`
}

type XCom struct {
	TaskId   string `json:"taskId"`
	Key      string `json:"key"`
	MapIndex int32  `json:"mapIndex"`
	Value    string `json:"value,omitempty"`
}

type XComs struct {
	XComs []XCom `json:"xcoms"`
}

// APIError is a non-2xx answer from Core, with the message Core sent.
type APIError struct {
	StatusCode int
	Message    string
	// RequestId is what every Core log line for the request carries, so a failure can be found in Splunk.
	RequestId string
}

func (e *APIError) Error() string {
	if e.RequestId == "" {
		return e.Message
	}
	return fmt.Sprintf("%s (request id: %s)", e.Message, e.RequestId)
}

// IsStatus reports whether err is an APIError with that status code.
func IsStatus(err error, status int) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == status
}

// Client calls the test-session API of the current context's Organization and workspace.
type Client struct {
	HTTP           *http.Client
	BaseURL        string
	Token          string
	OrganizationId string
	WorkspaceId    string
}

// NewClient uses the current context's domain and token. An empty workspaceId
// falls back to the context's workspace.
func NewClient(workspaceId string) (*Client, error) {
	c, err := context.GetCurrentContext()
	if err != nil {
		return nil, err
	}
	if workspaceId == "" {
		workspaceId = c.Workspace
	}
	if c.Organization == "" || workspaceId == "" {
		return nil, errors.New("no Organization or workspace selected: run astro login, or pass --workspace-id")
	}
	return &Client{
		HTTP:           &http.Client{Timeout: 60 * time.Second},
		BaseURL:        c.GetPublicRESTAPIURL("private/v1alpha1"),
		Token:          c.Token,
		OrganizationId: c.Organization,
		WorkspaceId:    workspaceId,
	}, nil
}

func (c *Client) sessionsPath() string {
	return fmt.Sprintf("/organizations/%s/workspaces/%s/test-sessions", c.OrganizationId, c.WorkspaceId)
}

func (c *Client) sessionPath(sessionId string) string {
	return c.sessionsPath() + "/" + url.PathEscape(sessionId)
}

func (c *Client) do(method, path string, query url.Values, body, out any) error {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(encoded)
	}
	target := c.BaseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(httpContext.Background(), method, target, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", c.Token)
	req.Header.Set("Content-Type", "application/json")
	// The private API only answers its own clients.
	req.Header.Set("X-Astro-Client-Identifier", "cli")
	req.Header.Set("X-Astro-Client-Version", version.CurrVersion)
	req.Header.Set("X-Client-Os-Identifier", runtime.GOOS+"-"+runtime.GOARCH)

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= http.StatusBadRequest {
		var apiErr struct {
			Message   string `json:"message"`
			RequestId string `json:"requestId"`
		}
		_ = json.Unmarshal(data, &apiErr)
		if apiErr.Message == "" {
			apiErr.Message = fmt.Sprintf("%s %s returned %d", method, path, resp.StatusCode)
		}
		// Core sets the header on every answer, generating one when the request carried none.
		if apiErr.RequestId == "" {
			apiErr.RequestId = resp.Header.Get("X-Request-Id")
		}
		return &APIError{StatusCode: resp.StatusCode, Message: apiErr.Message, RequestId: apiErr.RequestId}
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	return json.Unmarshal(data, out)
}

func (c *Client) Create(req CreateRequest) (*Session, error) {
	req.Client = clientAstroCli
	var session Session
	return &session, c.do(http.MethodPost, c.sessionsPath(), nil, req, &session)
}

func (c *Client) Get(sessionId string) (*Session, error) {
	var session Session
	return &session, c.do(http.MethodGet, c.sessionPath(sessionId), nil, nil, &session)
}

func (c *Client) List(name string, statuses ...string) ([]Session, error) {
	query := url.Values{}
	if name != "" {
		query.Set("name", name)
	}
	for _, status := range statuses {
		query.Add("statuses", status)
	}
	var list struct {
		TestSessions []Session `json:"testSessions"`
	}
	return list.TestSessions, c.do(http.MethodGet, c.sessionsPath(), query, nil, &list)
}

func (c *Client) End(sessionId string) (*Session, error) {
	var session Session
	return &session, c.do(http.MethodDelete, c.sessionPath(sessionId), nil, nil, &session)
}

func (c *Client) ImportErrors(sessionId string) (*ImportErrors, error) {
	var importErrors ImportErrors
	return &importErrors, c.do(http.MethodGet, c.sessionPath(sessionId)+"/import-errors", nil, nil, &importErrors)
}

func (c *Client) ListDags(sessionId, search string) (*Dags, error) {
	query := url.Values{"pageSize": {"100"}}
	if search != "" {
		query.Set("search", search)
	}
	var dags Dags
	return &dags, c.do(http.MethodGet, c.sessionPath(sessionId)+"/dags", query, nil, &dags)
}

// GetDagRaw is the Dag as Core answers it — structure, edges, task groups and the sandbox run's states — for a
// client that draws it, so nothing this package does not decode is lost on the way.
func (c *Client) GetDagRaw(sessionId, dagId string) (json.RawMessage, error) {
	var dag json.RawMessage
	return dag, c.do(http.MethodGet, c.sessionPath(sessionId)+"/dags/"+url.PathEscape(dagId), nil, nil, &dag)
}

// GetTaskRaw is one task in the sandbox run, with its mapped instances, as Core answers it.
func (c *Client) GetTaskRaw(sessionId, dagId, taskId string) (json.RawMessage, error) {
	var task json.RawMessage
	return task, c.do(http.MethodGet, c.sessionPath(sessionId)+"/dags/"+url.PathEscape(dagId)+"/tasks/"+url.PathEscape(taskId), nil, nil, &task)
}

func (c *Client) GetDag(sessionId, dagId string) (*Dag, error) {
	var dag Dag
	return &dag, c.do(http.MethodGet, c.sessionPath(sessionId)+"/dags/"+url.PathEscape(dagId), nil, nil, &dag)
}

func (c *Client) Run(sessionId, dagId string, req RunRequest) (*RunResponse, error) {
	var run RunResponse
	return &run, c.do(http.MethodPost, c.sessionPath(sessionId)+"/dags/"+url.PathEscape(dagId)+"/runs", nil, req, &run)
}

func (c *Client) Logs(sessionId, dagId, taskId string, mapIndex int32, continuationToken string) (*Logs, error) {
	query := url.Values{"mapIndex": {strconv.Itoa(int(mapIndex))}}
	if continuationToken != "" {
		query.Set("continuationToken", continuationToken)
	}
	var logs Logs
	return &logs, c.do(http.MethodGet, c.sessionPath(sessionId)+"/dags/"+url.PathEscape(dagId)+"/tasks/"+url.PathEscape(taskId)+"/logs", query, nil, &logs)
}

func (c *Client) XComs(sessionId, dagId, taskId string, mapIndex int32, key string) (*XComs, error) {
	query := url.Values{"mapIndex": {strconv.Itoa(int(mapIndex))}}
	if key != "" {
		query.Set("key", key)
	}
	var xcoms XComs
	return &xcoms, c.do(http.MethodGet, c.sessionPath(sessionId)+"/dags/"+url.PathEscape(dagId)+"/tasks/"+url.PathEscape(taskId)+"/xcoms", query, nil, &xcoms)
}
