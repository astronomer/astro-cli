package testsession

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

var (
	pollInterval = 5 * time.Second
	// logPollInterval is how often a followed log asks for new lines: close enough to read as live.
	logPollInterval   = 2 * time.Second
	ErrSessionEnded   = errors.New("test session has ended")
	ErrRunFailed      = errors.New("a task in the run failed")
	ErrNotReadyInTime = errors.New("test session's Deployment did not become ready in time")
)

// EndedError names why a session ended, so the user knows to start a new one.
func EndedError(session *Session) error {
	return fmt.Errorf("%w (%s): run astro deployment test-session start", ErrSessionEnded, session.EndReason)
}

// WaitReady polls the session until its Deployment is ready.
func WaitReady(client *Client, sessionId string, timeout time.Duration, out io.Writer) (*Session, error) {
	deadline := time.Now().Add(timeout)
	lastStatus := ""
	for {
		session, err := client.Get(sessionId)
		if err != nil {
			return nil, err
		}
		if session.Status != lastStatus {
			fmt.Fprintf(out, "Test session %s is %s\n", session.Id, session.Status)
			lastStatus = session.Status
		}
		switch session.Status {
		case StatusReady:
			return session, nil
		case StatusEnded:
			return nil, EndedError(session)
		}
		if time.Now().After(deadline) {
			return nil, ErrNotReadyInTime
		}
		time.Sleep(pollInterval)
	}
}

// FlatTask is a task with the path of task groups it sits in.
type FlatTask struct {
	Task
	Group string
}

// Tasks lists a Dag's tasks in structure order.
func Tasks(dag *Dag) []FlatTask {
	if dag.Structure == nil {
		return nil
	}
	var tasks []FlatTask
	var walk func(group TaskGroup, path string)
	walk = func(group TaskGroup, path string) {
		for _, child := range group.Children {
			if child.Task != nil {
				tasks = append(tasks, FlatTask{Task: *child.Task, Group: path})
			}
			if child.TaskGroup != nil {
				id := ""
				if child.TaskGroup.Id != nil {
					id = *child.TaskGroup.Id
				}
				walk(*child.TaskGroup, id)
			}
		}
	}
	walk(dag.Structure.Group, "")
	return tasks
}

func taskState(task Task) string {
	if task.State == nil || *task.State == "" {
		return "NONE"
	}
	return strings.ToUpper(*task.State)
}

var finishedStates = map[string]bool{"SUCCESS": true, "FAILED": true, "SKIPPED": true, "UPSTREAM_FAILED": true, "REMOVED": true}

// PrintDag prints a Dag's tasks with their state in the session's sandbox run.
func PrintDag(dag *Dag, out io.Writer) {
	fmt.Fprintf(out, "Dag %s\n", dag.DagId)
	for _, task := range Tasks(dag) {
		name := task.Id
		if task.Group != "" && !strings.HasPrefix(name, task.Group+".") {
			name = task.Group + "." + name
		}
		fmt.Fprintf(out, "  %-50s %-18s %s\n", name, taskState(task.Task), task.Operator)
	}
}

// FollowRun prints task state changes until the run's targets finish, then the
// logs of failed tasks. It returns ErrRunFailed when a task failed.
func FollowRun(client *Client, sessionId, dagId string, targets map[string]bool, out io.Writer) error {
	seen := map[string]string{}
	for {
		time.Sleep(pollInterval)
		dag, err := client.GetDag(sessionId, dagId)
		if err != nil {
			return err
		}
		pending := 0
		var failed []string
		for _, task := range Tasks(dag) {
			if len(targets) > 0 && !targets[task.Id] {
				continue
			}
			state := taskState(task.Task)
			if seen[task.Id] != state {
				fmt.Fprintf(out, "%s  %-50s %s\n", time.Now().Format("15:04:05"), task.Id, state)
				seen[task.Id] = state
			}
			if !finishedStates[state] {
				pending++
			}
			if state == "FAILED" || state == "UPSTREAM_FAILED" {
				failed = append(failed, task.Id)
			}
		}
		if pending > 0 {
			continue
		}
		for _, taskId := range failed {
			fmt.Fprintf(out, "\n--- logs: %s ---\n", taskId)
			if err := PrintLogs(client, sessionId, dagId, taskId, -1, false, out); err != nil {
				fmt.Fprintf(out, "could not read logs: %s\n", err)
			}
		}
		if len(failed) > 0 {
			return ErrRunFailed
		}
		return nil
	}
}

// PrintLogs prints a task instance's logs; follow keeps polling for new lines.
func PrintLogs(client *Client, sessionId, dagId, taskId string, mapIndex int32, follow bool, out io.Writer) error {
	token := ""
	for {
		logs, err := client.Logs(sessionId, dagId, taskId, mapIndex, token)
		if err != nil {
			return err
		}
		for _, entry := range logs.LogEntries {
			fmt.Fprintf(out, "[%s] %s %s\n", entry.Timestamp.Format(time.RFC3339), entry.LogLevel, entry.Message)
		}
		if logs.ContinuationToken != "" {
			token = logs.ContinuationToken
		}
		if !follow {
			return nil
		}
		time.Sleep(logPollInterval)
	}
}

// imageInputs are the files whose change needs an image deploy rather than a Dag-only one.
var imageInputs = []string{"Dockerfile", "requirements.txt", "packages.txt"}

// ImageDigest hashes the project's image inputs.
func ImageDigest(projectPath string) string {
	hash := sha256.New()
	names := append([]string(nil), imageInputs...)
	sort.Strings(names)
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(projectPath, name))
		if err != nil {
			continue
		}
		fmt.Fprintf(hash, "%s\x00%d\x00", name, len(data))
		hash.Write(data)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// NeedsImage reports whether the project adds anything to the base Astro
// Runtime image: requirements, OS packages, or Dockerfile steps past FROM. A
// fresh ephemeral Deployment runs the base image, so its first sync deploys one.
func NeedsImage(projectPath string) bool {
	for _, name := range []string{"requirements.txt", "packages.txt"} {
		if hasContent(filepath.Join(projectPath, name), "#") {
			return true
		}
	}
	data, err := os.ReadFile(filepath.Join(projectPath, "Dockerfile"))
	if err != nil {
		return false
	}
	steps := 0
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			steps++
		}
	}
	return steps > 1
}

func hasContent(path, commentPrefix string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, commentPrefix) {
			return true
		}
	}
	return false
}

// IsImageInput reports whether a changed path needs an image deploy.
func IsImageInput(projectPath, changed string) bool {
	rel, err := filepath.Rel(projectPath, changed)
	if err != nil {
		return false
	}
	for _, name := range imageInputs {
		if rel == name {
			return true
		}
	}
	return false
}
