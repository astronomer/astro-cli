package cloud

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/spf13/cobra"

	cloud "github.com/astronomer/astro-cli/cloud/deploy"
	"github.com/astronomer/astro-cli/cloud/testsession"
	"github.com/astronomer/astro-cli/config"
	"github.com/astronomer/astro-cli/docker"
)

var (
	testSessionDeploymentID   string
	testSessionTakeOver       bool
	testSessionRuntimeVersion string
	testSessionNoSync         bool
	testSessionWatch          bool
	testSessionImage          bool
	testSessionDagsOnly       bool
	testSessionTaskID         string
	testSessionGroupID        string
	testSessionFollow         bool
	testSessionMapIndex       int32
	testSessionXComKey        string
	testSessionJSON           bool
	testSessionReadyTimeout   = 20 * time.Minute
	// newTestSessionClient is swapped in tests.
	newTestSessionClient = testsession.NewClient
)

func newDeploymentTestSessionRootCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "test-session",
		Aliases: []string{"ts", "test-sessions"},
		Short:   "Test local code on an Astro Deployment",
		Long: "Start a test session for this project on an ephemeral Deployment, or attach one to an existing Deployment, " +
			"then sync local code to it and run Dags, task groups or single tasks there.",
		Hidden: true,
	}
	cmd.PersistentFlags().BoolVar(&testSessionJSON, "json", false, "Print results as JSON")
	cmd.AddCommand(
		newTestSessionStartCmd(out),
		newTestSessionSyncCmd(out),
		newTestSessionRunCmd(out),
		newTestSessionDagsCmd(out),
		newTestSessionShowCmd(out),
		newTestSessionTaskCmd(out),
		newTestSessionLogsCmd(out),
		newTestSessionXComCmd(out),
		newTestSessionStatusCmd(out),
		newTestSessionListCmd(out),
		newTestSessionStopCmd(out),
	)
	return cmd
}

func newTestSessionStartCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "start",
		Short: "Start a test session for this project",
		Long: "Start a test session for this project and sync its code. With no --deployment-id it creates an ephemeral Deployment " +
			"that is deleted when the session ends. With --deployment-id it attaches to that Deployment: syncs replace its Dags, " +
			"and nothing restores them when the session ends.",
		Args:    cobra.NoArgs,
		PreRunE: EnsureProjectDir,
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			return startTestSession(out)
		},
	}
	cmd.Flags().StringVarP(&testSessionDeploymentID, "deployment-id", "d", "", "Attach to this existing Deployment instead of creating an ephemeral one")
	cmd.Flags().BoolVar(&testSessionTakeOver, "take-over", false, "End the session holding the Deployment and take it over")
	cmd.Flags().StringVar(&testSessionRuntimeVersion, "runtime-version", "", "Astro Runtime version of an ephemeral Deployment. Defaults to the Dockerfile's")
	cmd.Flags().BoolVar(&testSessionNoSync, "no-sync", false, "Do not sync the project once the Deployment is ready")
	cmd.Flags().BoolVar(&testSessionDagsOnly, "dags-only", false, "Only ever deploy Dags to this session, never an image, so no sync needs Docker")
	return cmd
}

func newTestSessionSyncCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Deploy the project to the test session's Deployment",
		Long: "Deploy the project's Dags to the test session's Deployment and wait until they are live. " +
			"A change to the Dockerfile, requirements.txt or packages.txt deploys an image, which needs Docker.",
		Args:    cobra.NoArgs,
		PreRunE: EnsureProjectDir,
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			return syncTestSession(out)
		},
	}
	cmd.Flags().BoolVarP(&testSessionWatch, "watch", "w", false, "Sync again on every save")
	cmd.Flags().BoolVar(&testSessionImage, "image", false, "Deploy an image even when the image inputs have not changed")
	cmd.Flags().BoolVar(&testSessionDagsOnly, "dags-only", false, "Only ever deploy Dags to this session from now on, never an image")
	cmd.MarkFlagsMutuallyExclusive("image", "dags-only")
	return cmd
}

func newTestSessionRunCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "run DAG-ID",
		Short: "Run a Dag, task group or task in the test session",
		Long: "Run on the code the Deployment has. Tasks upstream of the targets are not run and read as successful; " +
			"a target sees the XComs of upstream tasks already run in this session.",
		Args:    cobra.ExactArgs(1),
		PreRunE: EnsureProjectDir,
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			return runTestSession(args[0], out)
		},
	}
	cmd.Flags().StringVarP(&testSessionTaskID, "task", "t", "", "Run only this task")
	cmd.Flags().StringVarP(&testSessionGroupID, "group", "g", "", "Run only this task group")
	cmd.Flags().BoolVarP(&testSessionFollow, "follow", "f", false, "Print task states until the run ends, then the logs of failed tasks")
	cmd.MarkFlagsMutuallyExclusive("task", "group")
	return cmd
}

func newTestSessionDagsCmd(out io.Writer) *cobra.Command {
	return &cobra.Command{
		Use:     "dags",
		Short:   "List the test session's Dags and import errors",
		Args:    cobra.NoArgs,
		PreRunE: EnsureProjectDir,
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			return listTestSessionDags(out)
		},
	}
}

func newTestSessionShowCmd(out io.Writer) *cobra.Command {
	return &cobra.Command{
		Use:     "show DAG-ID",
		Short:   "Show a Dag's tasks with their states in the test session",
		Args:    cobra.ExactArgs(1),
		PreRunE: EnsureProjectDir,
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			client, session, err := activeTestSession(true)
			if err != nil {
				return err
			}
			// Core's answer unchanged, edges and task groups included, for a client that draws the graph.
			if testSessionJSON {
				raw, err := client.GetDagRaw(session.SessionId, args[0])
				if err != nil {
					return err
				}
				return printJSON(out, raw)
			}
			dag, err := client.GetDag(session.SessionId, args[0])
			if err != nil {
				return err
			}
			testsession.PrintDag(dag, out)
			return nil
		},
	}
}

func newTestSessionTaskCmd(out io.Writer) *cobra.Command {
	return &cobra.Command{
		Use:     "task DAG-ID TASK-ID",
		Short:   "Show a task in the test session's sandbox run, with its mapped instances",
		Args:    cobra.ExactArgs(2),
		PreRunE: EnsureProjectDir,
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			client, session, err := activeTestSession(true)
			if err != nil {
				return err
			}
			task, err := client.GetTaskRaw(session.SessionId, args[0], args[1])
			if err != nil {
				return err
			}
			return printJSON(out, task)
		},
	}
}

func newTestSessionLogsCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "logs DAG-ID TASK-ID",
		Short:   "Print a task's logs in the test session",
		Args:    cobra.ExactArgs(2),
		PreRunE: EnsureProjectDir,
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			client, session, err := activeTestSession(true)
			if err != nil {
				return err
			}
			return testsession.PrintLogs(client, session.SessionId, args[0], args[1], testSessionMapIndex, testSessionFollow, out)
		},
	}
	cmd.Flags().Int32Var(&testSessionMapIndex, "map-index", -1, "The mapped task instance")
	cmd.Flags().BoolVarP(&testSessionFollow, "follow", "f", false, "Keep printing new log lines")
	return cmd
}

func newTestSessionXComCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "xcom DAG-ID TASK-ID",
		Short:   "Print a task's XComs in the test session",
		Args:    cobra.ExactArgs(2),
		PreRunE: EnsureProjectDir,
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			client, session, err := activeTestSession(true)
			if err != nil {
				return err
			}
			xcoms, err := client.XComs(session.SessionId, args[0], args[1], testSessionMapIndex, testSessionXComKey)
			if err != nil {
				return err
			}
			if testSessionJSON {
				return printJSON(out, xcoms)
			}
			for _, xcom := range xcoms.XComs {
				if xcom.Value != "" {
					fmt.Fprintf(out, "%s = %s\n", xcom.Key, xcom.Value)
				} else {
					fmt.Fprintln(out, xcom.Key)
				}
			}
			return nil
		},
	}
	cmd.Flags().Int32Var(&testSessionMapIndex, "map-index", -1, "The mapped task instance")
	cmd.Flags().StringVarP(&testSessionXComKey, "key", "k", "", "Print only this XCom, with its value")
	return cmd
}

func newTestSessionStatusCmd(out io.Writer) *cobra.Command {
	return &cobra.Command{
		Use:     "status",
		Short:   "Show this project's test session",
		Args:    cobra.NoArgs,
		PreRunE: EnsureProjectDir,
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			// A project with no session is an answer, not a failure, for a client polling it.
			if stored, err := testsession.LoadProjectSession(config.WorkingPath); err == nil && stored == nil && testSessionJSON {
				return printJSON(out, nil)
			}
			client, stored, err := activeTestSession(false)
			if err != nil {
				return err
			}
			session, err := client.Get(stored.SessionId)
			if err != nil {
				return err
			}
			if testSessionJSON {
				return printJSON(out, session)
			}
			printTestSession(out, session)
			return nil
		},
	}
}

func newTestSessionListCmd(out io.Writer) *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List your test sessions in the workspace",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			client, err := newTestSessionClient(workspaceID)
			if err != nil {
				return err
			}
			sessions, err := client.List("")
			if err != nil {
				return err
			}
			if testSessionJSON {
				return printJSON(out, sessions)
			}
			stored, _ := testsession.LoadProjectSession(config.WorkingPath)
			for i := range sessions {
				marker := " "
				if stored != nil && stored.SessionId == sessions[i].Id {
					marker = "*"
				}
				fmt.Fprintf(out, "%s %s  %-9s %-12s %-10s %s\n", marker, sessions[i].Id, sessions[i].Target, sessions[i].Status, sessions[i].Client, sessions[i].Name)
			}
			return nil
		},
	}
}

func newTestSessionStopCmd(out io.Writer) *cobra.Command {
	return &cobra.Command{
		Use:     "stop",
		Short:   "End this project's test session",
		Long:    "End this project's test session: delete its ephemeral Deployment, or release the lock on an attached one.",
		Args:    cobra.NoArgs,
		PreRunE: EnsureProjectDir,
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			client, stored, err := activeTestSession(false)
			if err != nil {
				return err
			}
			session, err := client.End(stored.SessionId)
			if err != nil && !testsession.IsStatus(err, http.StatusNotFound) {
				return err
			}
			if err := testsession.ClearProjectSession(config.WorkingPath); err != nil {
				return err
			}
			if testSessionJSON && session != nil {
				return printJSON(out, session)
			}
			fmt.Fprintf(out, "Ended test session %s\n", stored.SessionId)
			return nil
		},
	}
}

// activeTestSession returns this project's stored session. requireReady fails
// on one that ended elsewhere, and forgets it.
func activeTestSession(requireReady bool) (*testsession.Client, *testsession.ProjectSession, error) {
	stored, err := testsession.LoadProjectSession(config.WorkingPath)
	if err != nil {
		return nil, nil, err
	}
	if stored == nil {
		return nil, nil, errors.New("this project has no test session: run astro deployment test-session start")
	}
	client, err := newTestSessionClient(stored.WorkspaceId)
	if err != nil {
		return nil, nil, err
	}
	if !requireReady {
		return client, stored, nil
	}
	session, err := client.Get(stored.SessionId)
	if err != nil {
		return nil, nil, err
	}
	if session.Status == testsession.StatusEnded {
		_ = testsession.ClearProjectSession(config.WorkingPath)
		return nil, nil, testsession.EndedError(session)
	}
	return client, stored, nil
}

func startTestSession(out io.Writer) error {
	client, err := newTestSessionClient(workspaceID)
	if err != nil {
		return err
	}

	// A project has at most one session; start resumes it.
	if stored, _ := testsession.LoadProjectSession(config.WorkingPath); stored != nil {
		existing, err := client.Get(stored.SessionId)
		if err == nil && existing.Status != testsession.StatusEnded {
			if testSessionDeploymentID != "" && testSessionDeploymentID != existing.DeploymentId {
				return fmt.Errorf("this project already has test session %s on Deployment %s: stop it first", existing.Id, existing.DeploymentId)
			}
			fmt.Fprintf(out, "Resuming test session %s\n", existing.Id)
			return readyAndSync(client, existing.Id, out)
		}
		_ = testsession.ClearProjectSession(config.WorkingPath)
	}

	request := testsession.CreateRequest{Name: projectName(), Target: testsession.TargetEphemeral}
	if testSessionDeploymentID != "" {
		request.Target = testsession.TargetExisting
		request.DeploymentId = testSessionDeploymentID
		request.TakeOver = testSessionTakeOver
		fmt.Fprintf(out, "Attaching to Deployment %s. Syncs replace its Dags, and nothing restores them when the session ends.\n", testSessionDeploymentID)
	} else {
		request.RuntimeVersion = testSessionRuntimeVersion
		if request.RuntimeVersion == "" {
			request.RuntimeVersion = dockerfileRuntimeVersion(config.WorkingPath)
		}
	}

	session, err := client.Create(request)
	if testsession.IsStatus(err, http.StatusConflict) && !testSessionTakeOver {
		return fmt.Errorf("%w\nRun again with --take-over to end that session", err)
	}
	if err != nil {
		return err
	}
	// Stored as soon as it exists, so Ctrl-C leaves a session the next start picks up.
	if err := testsession.SaveProjectSession(config.WorkingPath, testsession.ProjectSession{
		SessionId:      session.Id,
		OrganizationId: session.OrganizationId,
		WorkspaceId:    session.WorkspaceId,
		DeploymentId:   session.DeploymentId,
		DagsOnly:       testSessionDagsOnly,
	}); err != nil {
		return err
	}
	fmt.Fprintf(out, "Started test session %s on %s Deployment %s\n", session.Id, strings.ToLower(session.Target), session.DeploymentId)
	return readyAndSync(client, session.Id, out)
}

func readyAndSync(client *testsession.Client, sessionId string, out io.Writer) error {
	session, err := testsession.WaitReady(client, sessionId, testSessionReadyTimeout, out)
	if err != nil {
		return err
	}
	if testSessionNoSync {
		printTestSession(out, session)
		return nil
	}
	return syncTestSession(out)
}

func syncTestSession(out io.Writer) error {
	client, stored, err := activeTestSession(true)
	if err != nil {
		return err
	}
	if testSessionDagsOnly && !stored.DagsOnly {
		stored.DagsOnly = true
		if err := testsession.SaveProjectSession(config.WorkingPath, *stored); err != nil {
			return err
		}
	}
	if err := deployToTestSession(client, stored, testSessionImage, out); err != nil {
		return err
	}
	if !testSessionWatch {
		return nil
	}
	return watchTestSession(client, stored, out)
}

// deployToTestSession runs astro deploy against the session's Deployment: Dags
// only, unless the image inputs changed since the last image deploy.
func deployToTestSession(client *testsession.Client, stored *testsession.ProjectSession, forceImage bool, out io.Writer) error {
	digest := testsession.ImageDigest(config.WorkingPath)
	firstSync := stored.ImageDigest == ""
	imageDeploy := forceImage ||
		(firstSync && testsession.NeedsImage(config.WorkingPath)) ||
		(!firstSync && stored.ImageDigest != digest)
	if imageDeploy && stored.DagsOnly {
		// Said every time, because what it costs shows up later as an import error, not here.
		fmt.Fprintln(out, "Deploying Dags only: the Deployment keeps its base Runtime image, so a Dag that imports a package "+
			"from requirements.txt or packages.txt will not import there.")
		imageDeploy = false
	}

	kind := "Dags"
	if imageDeploy {
		kind = "image and Dags"
	}
	fmt.Fprintf(out, "Syncing %s to Deployment %s...\n", kind, stored.DeploymentId)
	err := DeployImage(cloud.InputDeploy{
		Path:      config.WorkingPath,
		RuntimeID: stored.DeploymentId,
		WsID:      stored.WorkspaceId,
		// astro deploy's own default: only this path may be missing. It feeds the local pytest run, and is not
		// sent to the Deployment.
		EnvFile:       ".env",
		Dags:          !imageDeploy,
		WaitForStatus: true,
		WaitTime:      10 * time.Minute,
		Description:   "astro deployment test-session sync",
	}, astroV1Client, astroV1Alpha1Client)
	if err != nil {
		return err
	}
	if imageDeploy || firstSync {
		stored.ImageDigest = digest
		if err := testsession.SaveProjectSession(config.WorkingPath, *stored); err != nil {
			return err
		}
	}

	importErrors, err := client.ImportErrors(stored.SessionId)
	if err != nil {
		return err
	}
	for _, importError := range importErrors.ImportErrors {
		fmt.Fprintf(out, "Import error in %s:\n%s\n", importError.Filename, importError.StackTrace)
	}
	if len(importErrors.ImportErrors) > 0 {
		return errors.New("the synced code has import errors")
	}
	fmt.Fprintln(out, "Synced")
	return nil
}

const watchDebounce = 2 * time.Second

// watchTestSession syncs again after saves settle, until Ctrl-C.
func watchTestSession(client *testsession.Client, stored *testsession.ProjectSession, out io.Writer) error {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer watcher.Close()
	if err := addWatchDirs(watcher, config.WorkingPath); err != nil {
		return err
	}

	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt)
	defer signal.Stop(interrupt)

	fmt.Fprintln(out, "Watching for changes. Press Ctrl-C to stop; the test session keeps running.")
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	imageChanged := false
	for {
		select {
		case <-interrupt:
			return nil
		case event := <-watcher.Events:
			if ignoredWatchPath(event.Name) {
				continue
			}
			if event.Has(fsnotify.Create) {
				if info, err := os.Stat(event.Name); err == nil && info.IsDir() {
					_ = addWatchDirs(watcher, event.Name)
				}
			}
			imageChanged = imageChanged || testsession.IsImageInput(config.WorkingPath, event.Name)
			timer.Reset(watchDebounce)
		case err := <-watcher.Errors:
			fmt.Fprintf(out, "watch error: %s\n", err)
		case <-timer.C:
			if err := deployToTestSession(client, stored, imageChanged, out); err != nil {
				if errors.Is(err, testsession.ErrSessionEnded) {
					return err
				}
				fmt.Fprintf(out, "Sync failed: %s\n", err)
			}
			imageChanged = false
		}
	}
}

func addWatchDirs(watcher *fsnotify.Watcher, root string) error {
	return filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || !entry.IsDir() {
			return nil //nolint:nilerr
		}
		if path != root && ignoredWatchPath(path) {
			return filepath.SkipDir
		}
		return watcher.Add(path)
	})
}

func ignoredWatchPath(path string) bool {
	base := filepath.Base(path)
	return strings.HasPrefix(base, ".") || base == "__pycache__" || base == "node_modules" || base == "venv" || strings.HasSuffix(base, "~")
}

func runTestSession(dagID string, out io.Writer) error {
	client, stored, err := activeTestSession(true)
	if err != nil {
		return err
	}
	request := testsession.RunRequest{Type: "ALL"}
	switch {
	case testSessionTaskID != "":
		request = testsession.RunRequest{Type: "SINGLE", TaskId: testSessionTaskID}
	case testSessionGroupID != "":
		request = testsession.RunRequest{Type: "TASK_GROUP", TaskGroupId: testSessionGroupID}
	}
	run, err := client.Run(stored.SessionId, dagID, request)
	if err != nil {
		return err
	}
	if testSessionJSON && !testSessionFollow {
		return printJSON(out, run)
	}
	fmt.Fprintf(out, "Started %s\n", run.DagRunId)
	if !testSessionFollow {
		return nil
	}

	var targets map[string]bool
	if request.Type != "ALL" {
		dag, err := client.GetDag(stored.SessionId, dagID)
		if err != nil {
			return err
		}
		targets = map[string]bool{}
		for _, task := range testsession.Tasks(dag) {
			if task.Id == testSessionTaskID || (testSessionGroupID != "" && task.Group == testSessionGroupID) {
				targets[task.Id] = true
			}
		}
	}
	return testsession.FollowRun(client, stored.SessionId, dagID, targets, out)
}

func listTestSessionDags(out io.Writer) error {
	client, stored, err := activeTestSession(true)
	if err != nil {
		return err
	}
	dags, err := client.ListDags(stored.SessionId, "")
	if err != nil {
		return err
	}
	importErrors, err := client.ImportErrors(stored.SessionId)
	if err != nil {
		return err
	}
	if testSessionJSON {
		return printJSON(out, map[string]any{"dags": dags.Dags, "importErrors": importErrors.ImportErrors})
	}
	for _, dag := range dags.Dags {
		fmt.Fprintln(out, dag.DagId)
	}
	for _, importError := range importErrors.ImportErrors {
		fmt.Fprintf(out, "\nImport error in %s:\n%s\n", importError.Filename, importError.StackTrace)
	}
	return nil
}

func printTestSession(out io.Writer, session *testsession.Session) {
	fmt.Fprintf(out, "Test session %s\n", session.Id)
	fmt.Fprintf(out, "  Status:     %s\n", session.Status)
	if session.EndReason != "" {
		fmt.Fprintf(out, "  Ended:      %s\n", session.EndReason)
	}
	fmt.Fprintf(out, "  Deployment: %s (%s)\n", session.DeploymentId, strings.ToLower(session.Target))
	if session.ExpiresAt != nil {
		fmt.Fprintf(out, "  Expires in: %s without activity\n", time.Until(*session.ExpiresAt).Round(time.Minute))
	}
}

func printJSON(out io.Writer, value any) error {
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

// projectName names the session after the project, so its sessions are easy to find.
func projectName() string {
	if name := config.CFG.ProjectName.GetString(); name != "" {
		return name
	}
	return filepath.Base(config.WorkingPath)
}

// dockerfileRuntimeVersion is the Astro Runtime tag in the project's
// Dockerfile, without its Python suffix, or empty when there is none.
func dockerfileRuntimeVersion(projectPath string) string {
	cmds, err := docker.ParseFile(filepath.Join(projectPath, "Dockerfile"))
	if err != nil {
		return ""
	}
	_, tag := docker.GetImageTagFromParsedFile(cmds)
	if i := strings.Index(tag, "-python"); i >= 0 {
		tag = tag[:i]
	}
	return strings.TrimSuffix(tag, "-base")
}
