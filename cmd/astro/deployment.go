package astro

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/pkg/errors"
	"github.com/spf13/cobra"

	airflowversions "github.com/astronomer/astro-cli/airflow_versions"
	"github.com/astronomer/astro-cli/cmd/cliout"
	"github.com/astronomer/astro-cli/internal/platform/astro/clients/astrov1"
	"github.com/astronomer/astro-cli/internal/platform/astro/deployment"
	"github.com/astronomer/astro-cli/internal/platform/astro/organization"
	"github.com/astronomer/astro-cli/internal/platform/astro/team"
	"github.com/astronomer/astro-cli/internal/platform/astro/user"
	"github.com/astronomer/astro-cli/pkg/httputil"
	"github.com/astronomer/astro-cli/pkg/input"
)

const (
	enable    = "enable"
	disable   = "disable"
	standard  = "standard"
	dedicated = "dedicated"

	// --type also takes the deployment types the API names, as `deployment
	// inspect` prints them.
	hostedStandard  = "HOSTED_STANDARD"
	hostedShared    = "HOSTED_SHARED"
	hostedDedicated = "HOSTED_DEDICATED"

	deploymentWaitTime = 600 * time.Second
)

var (
	label                      string
	runtimeVersion             string
	deploymentID               string
	deploymentName             string
	envFile                    string
	logsKeyword                string
	forceDelete                bool
	description                string
	clusterID                  string
	dagDeploy                  string
	schedulerAU                int
	schedulerReplicas          int
	updateSchedulerReplicas    int
	updateSchedulerAU          int
	forceUpdate                bool
	allDeployments             bool
	warnLogs                   bool
	errorLogs                  bool
	infoLogs                   bool
	waitForStatus              bool
	waitTimeForDeployment      time.Duration
	logCount                   = 500
	variableKey                string
	variableValue              string
	useEnvFile                 bool
	makeSecret                 bool
	executor                   string
	cloudProvider              string
	region                     string
	schedulerSize              string
	highAvailability           string
	developmentMode            string
	deleteProtection           string
	cicdEnforcement            string
	defaultTaskPodMemory       string
	resourceQuotaCPU           string
	resourceQuotaMemory        string
	defaultTaskPodCPU          string
	addDeploymentRole          string
	updateDeploymentRole       string
	workloadIdentity           string
	until                      string
	forDuration                string
	removeOverride             bool
	forceOverride              bool
	deploymentNoOpen           bool
	logApiserver               bool
	logWebserver               bool
	logScheduler               bool
	logWorkers                 bool
	logTriggerer               bool
	logDagProcessor            bool
	logComponents              []string
	flagRemoteExecutionEnabled bool
	flagAllowedIPAddressRanges string
	flagTaskLogBucket          string
	flagTaskLogURLPattern      string
	allowedIPAddressRanges     *[]string
	taskLogBucket              *string
	taskLogURLPattern          *string
	deploymentListOutput       cliout.Format
	deploymentUserOutput       cliout.Format
	deploymentTeamOutput       cliout.Format

	deploymentType                = standard
	deploymentVariableListExample = `  # List a Deployment's variables
  astro deployment variable list --deployment <DEPLOYMENT_ID>

  # Show one variable
  astro deployment variable list --deployment <DEPLOYMENT_ID> --key FOO

  # Save a Deployment's variables to an environment file
  astro deployment variable list --deployment <DEPLOYMENT_ID> --save --env .env.my-deployment`
	deploymentVariableCreateExample = `  # Create two variables
  astro deployment variable create FOO=BAR FOO2=BAR2 --deployment <DEPLOYMENT_ID>

  # Create them as secrets
  astro deployment variable create FOO=BAR FOO2=BAR2 --deployment <DEPLOYMENT_ID> --secret

  # Create variables from an environment file
  astro deployment variable create --deployment <DEPLOYMENT_ID> --load --env .env.my-deployment`
	deploymentVariableUpdateExample = `  # Update two variables, creating any that do not exist
  astro deployment variable update FOO=NEWBAR FOO2=NEWBAR2 --deployment <DEPLOYMENT_ID>

  # Update them as secrets
  astro deployment variable update FOO=NEWBAR FOO2=NEWBAR2 --deployment <DEPLOYMENT_ID> --secret

  # Update variables from an environment file
  astro deployment variable update --deployment <DEPLOYMENT_ID> --load --env .env.my-deployment`
	httpClient              = httputil.NewHTTPClient()
	errInvalidExecutor      = errors.New("not a valid executor")
	errInvalidCloudProvider = errors.New("not a valid cloud provider. It can only be gcp, azure or aws")
)

func newDeploymentRootCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "deployment",
		Aliases: []string{"de", "deployments"},
		Short:   "Manage your Deployments running on Astronomer",
		Long:    "Create or manage Deployments running on Astro according to your Organization and Workspace permissions.",
	}
	cmd.PersistentPreRunE = followProjectPreRun(cmd)
	deleteCmd := newDeploymentDeleteCmd(out)
	cmd.AddCommand(
		newDeploymentListCmd(out),
		deleteCmd,
		newDeploymentCreateCmd(out),
		newDeploymentLogsCmd(out),
		newDeploymentUpdateCmd(out),
		newDeploymentVariableRootCmd(out),
		newDeploymentWorkerQueueRootCmd(out),
		newDeploymentInspectCmd(out),
		newDeploymentUserRootCmd(out),
		newDeploymentTeamRootCmd(out),
		newDeploymentTokenRootCmd(out),
		newDeploymentBundleRootCmd(out),
		newDeploymentHibernateCmd(out),
		newDeploymentWakeUpCmd(out),
		newDeploymentOpenCmd(out),
	)
	cmd.AddCommand(cliout.RemovedAlias("de", deleteCmd))
	cmd.AddCommand(newRemovedDeploymentObjectCmds()...)
	for _, c := range cmd.Commands() {
		switch c.Name() {
		case "inspect", "logs", "update", "delete", "hibernate", "wake-up", "open":
			if c.Annotations == nil {
				c.Annotations = map[string]string{}
			}
			c.Annotations[deploymentArgAnnotation] = "true"
		}
	}
	applyPreferredFlagsIn(cmd)
	return cmd
}

func newDeploymentTeamRootCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "team",
		Aliases: []string{"te", "teams"},
		Short:   "Manage teams in your Astro Deployment",
		Long:    "Manage teams in your Astro Deployment.",
	}
	cmd.SetOut(out)
	cmd.AddCommand(
		newDeploymentTeamListCmd(out),
		newDeploymentTeamUpdateCmd(out),
		newDeploymentTeamRemoveCmd(out),
		newDeploymentTeamAddCmd(out),
	)
	addDeploymentFlag(cmd.PersistentFlags(), "Deployment whose teams you'd like to manage: a Deployment id, or a link name from pyproject.toml. Run 'astro deployment list' to find valid IDs", deploymentTargets{id: &deploymentID}, oneXDeploymentID)
	addOneXWorkspaceIDNoOp(cmd.PersistentFlags())
	cliout.AddOutputFlag(cmd, &deploymentTeamOutput)
	return cmd
}

func newDeploymentTeamListCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List all the teams in an Astro Deployment",
		Long:    "List all teams and their roles in a Deployment.",
		Example: `  # List the teams in a Deployment
  astro deployment team list --deployment <DEPLOYMENT_ID>

  # List them as JSON
  astro deployment team list --deployment <DEPLOYMENT_ID> -o json`,
	}
	addListLimit(cmd, "teams", "", func(cmd *cobra.Command, limit int) error {
		return listDeploymentTeam(cmd.Context(), out, cmd.ErrOrStderr(), limit)
	})
	return cmd
}

func newDeploymentTeamRemoveCmd(out io.Writer) *cobra.Command {
	cmd := cliout.Args(&cobra.Command{
		Use:     "remove",
		Aliases: []string{"rm"},
		Short:   "Remove a team from an Astro Deployment",
		Long:    "Remove a team's role from a Deployment. Team members lose Deployment access unless they have access through another team or a direct user role assignment.",
		Example: `  # Remove a team from a Deployment
  astro deployment team remove <TEAM_ID> --deployment <DEPLOYMENT_ID>`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return removeDeploymentTeam(cmd.Context(), args, out, cmd.ErrOrStderr())
		},
	}, cliout.Optional("TEAM_ID"))
	return cmd
}

func listDeploymentTeam(ctx context.Context, out, errOut io.Writer, limit int) error {
	if deploymentID == "" {
		return errRequiredFlag("deployment", "astro deployment list")
	}

	return team.ListDeploymentTeamsWithFormat(ctx, astroV1Client, deploymentID, limit, cliout.Renderer{Format: deploymentTeamOutput, Out: out, Err: errOut})
}

func removeDeploymentTeam(ctx context.Context, args []string, out, errOut io.Writer) error {
	if deploymentID == "" {
		return errRequiredFlag("deployment", "astro deployment list")
	}
	var id string

	// if an id was provided in the args we use it
	if len(args) > 0 {
		id = args[0]
	}
	if id == "" {
		if err := mayPick("a team", teamIDAnswer); err != nil {
			return err
		}
	}
	r, err := team.RemoveDeploymentTeam(ctx, id, deploymentID, astroV1Client)
	if err != nil {
		return err
	}
	return renderLines(deploymentTeamOutput, out, errOut, &r, fmt.Sprintf("Removed team %s from Deployment %s", r.Name, r.DeploymentID))
}

func newDeploymentTeamAddCmd(out io.Writer) *cobra.Command {
	cmd := cliout.Args(&cobra.Command{
		Use:   "add",
		Short: "Add a team to an Astro Deployment with a specific role",
		Long:  "Add a team to an Astro Deployment with a specific role: DEPLOYMENT_ADMIN or a custom role name.",
		Example: `  # Add a team to a Deployment as an admin
  astro deployment team add <TEAM_ID> --deployment <DEPLOYMENT_ID>

  # Add it with a custom role
  astro deployment team add <TEAM_ID> --deployment <DEPLOYMENT_ID> --role <CUSTOM_ROLE>`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return addDeploymentTeam(cmd.Context(), args, out, cmd.ErrOrStderr())
		},
	}, cliout.Optional("TEAM_ID"))
	addDeploymentFlag(cmd.Flags(), "Deployment to add the team to: a Deployment id, or a link name from pyproject.toml. Run 'astro deployment list' to find valid IDs", deploymentTargets{id: &deploymentID}, oneXDeploymentID)
	cmd.Flags().StringVar(&addDeploymentRole, "role", "DEPLOYMENT_ADMIN", "The role for the "+
		"new team: DEPLOYMENT_ADMIN or a custom role name")
	return cmd
}

func addDeploymentTeam(ctx context.Context, args []string, out, errOut io.Writer) error {
	if deploymentID == "" {
		return errRequiredFlag("deployment", "astro deployment list")
	}
	var id string

	if len(args) > 0 {
		id = args[0]
	}
	if id == "" {
		if err := mayPick("a team", teamIDAnswer); err != nil {
			return err
		}
	}
	t, err := team.AddDeploymentTeam(ctx, id, addDeploymentRole, deploymentID, astroV1Client)
	if err != nil {
		return err
	}
	return renderLines(deploymentTeamOutput, out, errOut, &t, fmt.Sprintf("Added team %s to the Deployment with role %s", t.ID, t.DeploymentRole))
}

func newDeploymentTeamUpdateCmd(out io.Writer) *cobra.Command {
	cmd := cliout.Args(&cobra.Command{
		Use:     "update",
		Aliases: []string{"up"},
		Short:   "Update the role of a team in an Astro Deployment",
		Long:    "Update the role of a team in an Astro Deployment to DEPLOYMENT_ADMIN or a custom role name.",
		Example: `  # Make a team an admin of a Deployment
  astro deployment team update <TEAM_ID> --deployment <DEPLOYMENT_ID> --role DEPLOYMENT_ADMIN`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return updateDeploymentTeam(cmd.Context(), args, out, cmd.ErrOrStderr())
		},
	}, cliout.Optional("TEAM_ID"))
	cmd.Flags().StringVar(&updateDeploymentRole, "role", "", "The new role for the "+
		"team: DEPLOYMENT_ADMIN or a custom role name")
	return cmd
}

func updateDeploymentTeam(ctx context.Context, args []string, out, errOut io.Writer) error {
	if deploymentID == "" {
		return errRequiredFlag("deployment", "astro deployment list")
	}
	var id string

	// if an id was provided in the args we use it
	if len(args) > 0 {
		id = args[0]
	}
	if updateDeploymentRole == "" {
		// no role was provided so ask the user for it
		answer, err := input.Text("Enter a Deployment role or custom role name to update team: ", input.AnsweredBy("--role"))
		if err != nil {
			return err
		}
		updateDeploymentRole = answer
	}

	if id == "" {
		if err := mayPick("a team", teamIDAnswer); err != nil {
			return err
		}
	}
	t, err := team.UpdateDeploymentTeamRole(ctx, id, updateDeploymentRole, deploymentID, astroV1Client)
	if err != nil {
		return err
	}
	return renderLines(deploymentTeamOutput, out, errOut, &t, fmt.Sprintf("Updated Deployment team %s to %s", t.ID, t.DeploymentRole))
}

func newDeploymentUserRootCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "user",
		Aliases: []string{"us", "users"},
		Short:   "Manage users in your Astro Deployment",
		Long:    "Manage users in your Astro Deployment.",
	}
	cmd.SetOut(out)
	cmd.AddCommand(
		newDeploymentUserListCmd(out),
		newDeploymentUserUpdateCmd(out),
		newDeploymentUserRemoveCmd(out),
		newDeploymentUserAddCmd(out),
	)
	addDeploymentFlag(cmd.PersistentFlags(), "Deployment whose users you'd like to manage: a Deployment id, or a link name from pyproject.toml. Run 'astro deployment list' to find valid IDs", deploymentTargets{id: &deploymentID}, oneXDeploymentID)
	addOneXWorkspaceIDNoOp(cmd.PersistentFlags())
	cliout.AddOutputFlag(cmd, &deploymentUserOutput)
	return cmd
}

func newDeploymentUserAddCmd(out io.Writer) *cobra.Command {
	cmd := cliout.Args(&cobra.Command{
		Use:   "add",
		Short: "Add a user to an Astro Deployment with a specific role",
		Long:  "Add a user to an Astro Deployment with a specific role: DEPLOYMENT_ADMIN or a custom role name.",
		Example: `  # Add a user to a Deployment as an admin
  astro deployment user add user@company.com --deployment <DEPLOYMENT_ID>

  # Add them with a custom role
  astro deployment user add user@company.com --deployment <DEPLOYMENT_ID> --role <CUSTOM_ROLE>`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return addDeploymentUser(cmd.Context(), args, out, cmd.ErrOrStderr())
		},
	}, cliout.Optional("EMAIL"))
	cmd.Flags().StringVar(&addDeploymentRole, "role", "DEPLOYMENT_ADMIN", "The role for the "+
		"new user: DEPLOYMENT_ADMIN or a custom role name")
	return cmd
}

func newDeploymentUserListCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List all the users in an Astro Deployment",
		Long:    "List all users and their roles in a Deployment.",
		Example: `  # List the users in a Deployment
  astro deployment user list --deployment <DEPLOYMENT_ID>

  # List them as JSON
  astro deployment user list --deployment <DEPLOYMENT_ID> -o json`,
	}
	addListLimit(cmd, "users", "", func(cmd *cobra.Command, limit int) error {
		return listDeploymentUser(cmd.Context(), out, cmd.ErrOrStderr(), limit)
	})
	return cmd
}

func newDeploymentUserUpdateCmd(out io.Writer) *cobra.Command {
	cmd := cliout.Args(&cobra.Command{
		Use:     "update",
		Aliases: []string{"up"},
		Short:   "Update the role of a user in an Astro Deployment",
		Long:    "Update the role of a user in an Astro Deployment to DEPLOYMENT_ADMIN or a custom role name.",
		Example: `  # Make a user an admin of a Deployment
  astro deployment user update user@company.com --deployment <DEPLOYMENT_ID> --role DEPLOYMENT_ADMIN`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return updateDeploymentUser(cmd.Context(), args, out, cmd.ErrOrStderr())
		},
	}, cliout.Optional("EMAIL"))
	cmd.Flags().StringVar(&updateDeploymentRole, "role", "", "The new role for the "+
		"user: DEPLOYMENT_ADMIN or a custom role name")
	return cmd
}

func newDeploymentUserRemoveCmd(out io.Writer) *cobra.Command {
	cmd := cliout.Args(&cobra.Command{
		Use:     "remove",
		Aliases: []string{"rm"},
		Short:   "Remove a user from an Astro Deployment",
		Long:    "Remove a user's direct role from a Deployment. The user may retain access through team membership.",
		Example: `  # Remove a user's direct role from a Deployment
  astro deployment user remove user@company.com --deployment <DEPLOYMENT_ID>`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return removeDeploymentUser(cmd.Context(), args, out, cmd.ErrOrStderr())
		},
	}, cliout.Optional("EMAIL"))
	return cmd
}

func newDeploymentListCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List all Deployments running in your Astronomer Workspace",
		Long:    "List all Deployments running in your Astronomer Workspace. Switch Workspaces to see other Deployments in your Organization.",
		Example: `  # List the Deployments in the current Workspace
  astro deployment list

  # List Deployments across all Workspaces
  astro deployment list --all

  # List them as JSON
  astro deployment list -o json`,
	}
	addListLimit(cmd, "Deployments", "", func(cmd *cobra.Command, limit int) error {
		return deploymentList(cmd, out, limit)
	})
	cmd.Flags().BoolVarP(&allDeployments, "all", "a", false, "Show deployments across all workspaces")
	markWorkspaceChoice(cmd.Flags().Lookup("all"))
	addDeploymentWorkspaceFlag(cmd.Flags())
	cliout.AddOutputFlag(cmd, &deploymentListOutput)
	return cmd
}

func newDeploymentLogsCmd(out io.Writer) *cobra.Command {
	cmd := cliout.Args(&cobra.Command{
		Use:     "logs",
		Aliases: []string{"l"},
		Short:   "Show an Astro Deployment's logs",
		Long:    "Show an Astro Deployment's logs, from every component unless flags such as --scheduler or --component pick some. Use flags to determine what log level to show. Only the last 24 hours of logs are searched; older logs are not available through this command.",
		Example: `  # Show a Deployment's logs
  astro deployment logs <DEPLOYMENT_ID>

  # Show up to 50 of the scheduler's error logs
  astro deployment logs <DEPLOYMENT_ID> --scheduler --error --log-count 50

  # Show logs that contain a phrase
  astro deployment logs --deployment my-deployment --keyword "task failed"`,
		RunE: func(cmd *cobra.Command, args []string) error { return deploymentLogs(cmd, args, out) },
	}, cliout.Optional("DEPLOYMENT_ID"))
	cmd.Flags().BoolVar(&warnLogs, "warn", false, "Show logs with a log level of 'warning'")
	cmd.Flags().BoolVar(&errorLogs, "error", false, "Show logs with a log level of 'error'")
	cmd.Flags().BoolVar(&infoLogs, "info", false, "Show logs with a log level of 'info'")
	cmd.Flags().StringVar(&logsKeyword, "keyword", "", "Show logs that contain this exact keyword or phrase")
	cmd.Flags().IntVar(&logCount, "log-count", logCount, "Maximum number of logs to show, from the last 24 hours")
	addDeploymentFlag(cmd.Flags(), "Deployment to show logs of: a link name from pyproject.toml, a Deployment id, or a Deployment name", deploymentTargets{name: &deploymentName}, oneXDeploymentName)
	addDeploymentWorkspaceFlagWithoutLetter(cmd.Flags())
	cmd.Flags().BoolVar(&logWebserver, "webserver", false, "Show logs from the webserver")
	cmd.Flags().BoolVar(&logApiserver, "apiserver", false, "Show logs from the api server")
	cmd.Flags().BoolVar(&logScheduler, "scheduler", false, "Show logs from the scheduler")
	cmd.Flags().BoolVar(&logWorkers, "workers", false, "Show logs from the workers")
	cmd.Flags().BoolVar(&logTriggerer, "triggerer", false, "Show logs from the triggerer")
	cmd.Flags().BoolVar(&logDagProcessor, "dag-processor", false, "Show logs from the Dag processor")
	cmd.Flags().StringSliceVar(&logComponents, "component", nil, "Show logs from a component by name, repeatable or comma-separated, instead of a flag such as --scheduler or --triggerer")
	cliout.AddOutputFlag(cmd, &deploymentLogsOutput)
	return cmd
}

func newDeploymentCreateCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "create",
		Aliases: []string{"cr"},
		Short:   "Create a new Astro Deployment",
		Long:    "Create a Deployment, an Airflow environment running on Astro. Options include the executor type (Celery, Kubernetes, Astro), runtime version, worker queues, cloud provider, and region. On hosted Astro, a Deployment can be standard (shared infrastructure) or dedicated (isolated cluster). Use --clone to copy an existing Deployment. Use --wait to block until the Deployment is healthy.",
		Example: deploymentCreateExample,
		RunE: func(cmd *cobra.Command, args []string) error {
			return deploymentCreate(cmd, args, out)
		},
	}
	cmd.Flags().StringVarP(&label, "name", "n", "", "The Deployment's name. If the name contains a space, specify the entire name within quotes \"\" ")
	addWorkspaceFlag(cmd.Flags(), &workspaceID, "w", "Workspace to create the Deployment in", oneXWorkspaceID)
	cmd.Flags().StringVar(&description, "description", "", "Description of the Deployment. If the description contains a space, specify the entire description in quotes \"\"")
	cmd.Flags().StringVar(&runtimeVersion, "runtime-version", "", "Runtime version for the Deployment")
	cmd.Flags().StringVar(&dagDeploy, "dag-deploy", "", "Enable or disable Dag-only deploys for the Deployment")
	cmd.Flags().StringVar(&executor, "executor", "CeleryExecutor", "The executor to use for the Deployment: CeleryExecutor, KubernetesExecutor or AstroExecutor")
	cmd.Flags().StringVar(&cicdEnforcement, "cicd-enforcement", "", "When enabled CI/CD Enforcement where deploys to Deployment must use an API Key or Token. This essentially forces Deploys to happen through CI/CD. Possible values disable/enable")
	cmd.Flags().StringVar(&cloneSource, "clone", "", cloneFlagUsage)
	cmd.Flags().BoolVar(&waitForStatus, "wait", false, "Wait for the Deployment to become healthy before ending the command")
	cmd.Flags().DurationVar(&waitTimeForDeployment, "wait-time", deploymentWaitTime, "Wait time for the Deployment to become healthy before ending the command. Can only be used with --wait=true")
	addInertCleanOutputFlag(cmd)
	cmd.Flags().StringVar(&workloadIdentity, "workload-identity", "", "The Workload Identity to use for the Deployment")
	if organization.IsOrgHosted() {
		cmd.Flags().StringVar(&deploymentType, "type", standard, "The type of the Deployment: standard or dedicated")
		cmd.Flags().StringVar(&defaultTaskPodCPU, "default-task-pod-cpu", "", "The default task pod CPU to use for the Deployment. Example value: 0.25")
		cmd.Flags().StringVar(&defaultTaskPodMemory, "default-task-pod-memory", "", "The default task pod memory to use for the Deployment. Example value: 0.5Gi")
		cmd.Flags().StringVar(&resourceQuotaCPU, "resource-quota-cpu", "", "The Deployment's CPU resource quota. Example value: 10")
		cmd.Flags().StringVar(&resourceQuotaMemory, "resource-quota-memory", "", "The Deployment's memory resource quota. Example value: 20Gi")
		cmd.Flags().StringVar(&cloudProvider, "cloud-provider", "azure", "The cloud provider to use for the Deployment: gcp, aws or azure")
		cmd.Flags().StringVar(&region, "region", "", "The cloud provider region to use for the Deployment")
		cmd.Flags().StringVar(&schedulerSize, "scheduler-size", "", "The size of scheduler for the Deployment. Possible values can be small, medium, large, extra_large")
		cmd.Flags().StringVar(&highAvailability, "high-availability", "disable", "Enables High Availability for the Deployment")
		cmd.Flags().StringVar(&developmentMode, "development-mode", "disable", "Set to 'enable' to enable development-only features such as hibernation. When enabled, the Deployment will not have guaranteed uptime SLAs")
		cmd.Flags().StringVar(&deleteProtection, "delete-protection", "", "Whether the Deployment is protected from deletion until protection is disabled: enable or disable")
		cmd.Flags().BoolVar(&flagRemoteExecutionEnabled, "remote-execution-enabled", false, "Enables Remote Execution for the Deployment")
		cmd.Flags().StringVar(&flagAllowedIPAddressRanges, "allowed-ip-address-ranges", "", "A comma-separated list of allowed IP address ranges for the Deployment. By default, there's no IP restriction. Example: 203.0.113.0/24,198.51.100.42/32")
		cmd.Flags().StringVar(&flagTaskLogBucket, "task-log-bucket", "", "The bucket to use for storing task logs. Example: s3://my-bucket/airflow-logs")
		cmd.Flags().StringVar(&flagTaskLogURLPattern, "task-log-url-pattern", "", "The URL pattern to use for accessing task logs. Example: dag_id={{ ti.dag_id }}/run_id={{ ti.run_id }}/task_id={{ ti.task_id }}/{% if ti.map_index >= 0 %}map_index={{ ti.map_index }}/{% endif %}attempt={{ try_number|default(ti.try_number) }}/{{ ti.id }}.log")
	} else {
		cmd.Flags().IntVar(&schedulerAU, "scheduler-au", 0, "The Deployment's scheduler resources in AUs")
		cmd.Flags().IntVar(&schedulerReplicas, "scheduler-replicas", 0, "The number of scheduler replicas for the Deployment")
	}
	cmd.Flags().StringVar(&clusterID, "cluster-id", "", "Cluster to create the Deployment in. Run \"astro organization cluster list\" to see your Organization's cluster IDs")
	cmd.Flags().BoolVarP(&forceUpdate, "yes", "y", false, "Don't ask for confirmation, including after a warning about the Deployment's CI/CD enforcement")
	cliout.AddOutputFlag(cmd, &deploymentOutput)
	return cmd
}

func newDeploymentUpdateCmd(out io.Writer) *cobra.Command {
	cmd := cliout.Args(&cobra.Command{
		Use:     "update",
		Aliases: []string{"up"},
		Short:   "Update an Astro Deployment",
		Long:    "Update the configuration for an Astro Deployment. All flags are optional",
		Example: `  # Rename a Deployment
  astro deployment update <DEPLOYMENT_ID> --name etl-prod

  # Require deploys to the Deployment to use an API token
  astro deployment update <DEPLOYMENT_ID> --cicd-enforcement enable`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return deploymentUpdate(cmd, args, out)
		},
	}, cliout.Optional("DEPLOYMENT_ID"))
	cmd.Flags().StringVarP(&label, "name", "n", "", "Update the Deployment's name. If the new name contains a space, specify the entire name within quotes \"\" ")
	addWorkspaceFlag(cmd.Flags(), &workspaceID, "w", "Workspace the Deployment is located in", oneXWorkspaceID)
	cmd.Flags().StringVar(&description, "description", "", "Description of the Deployment. If the description contains a space, specify the entire description in quotes \"\"")
	cmd.Flags().StringVar(&executor, "executor", "", "The executor to use for the Deployment: CeleryExecutor, KubernetesExecutor or AstroExecutor")
	cmd.Flags().BoolVarP(&forceUpdate, "yes", "y", false, "Don't ask for confirmation, including after a warning about the Deployment's CI/CD enforcement")
	cmd.Flags().StringVar(&cicdEnforcement, "cicd-enforcement", "", "Whether deploys to the Deployment must use an API key or token, which forces them through CI/CD: enable or disable")
	addDeploymentFlag(cmd.Flags(), "Deployment to update: a link name from pyproject.toml, a Deployment id, or a Deployment name", deploymentTargets{name: &deploymentName, withhold: true}, oneXDeploymentName)
	cmd.Flags().StringVar(&dagDeploy, "dag-deploy", "", "Enable or disable Dag-only deploys for the Deployment")
	addInertCleanOutputFlag(cmd)
	cmd.Flags().StringVar(&workloadIdentity, "workload-identity", "", "The Workload Identity to use for the Deployment")
	if organization.IsOrgHosted() {
		cmd.Flags().StringVar(&schedulerSize, "scheduler-size", "", "The size of Scheduler for the Deployment. Possible values can be small, medium, large, extra_large")
		cmd.Flags().StringVar(&highAvailability, "high-availability", "", "Enables High Availability for the Deployment")
		cmd.Flags().StringVar(&defaultTaskPodCPU, "default-task-pod-cpu", "", "The Default Task Pod CPU to use for the Deployment. Example value: 0.25")
		cmd.Flags().StringVar(&defaultTaskPodMemory, "default-task-pod-memory", "", "The Default Taks Pod Memory to use for the Deployment. Example value: 0.5Gi")
		cmd.Flags().StringVar(&resourceQuotaCPU, "resource-quota-cpu", "", "The Resource Quota CPU to use for the Deployment. Example value: 10")
		cmd.Flags().StringVar(&resourceQuotaMemory, "resource-quota-memory", "", "The Resource Quota Memory to use for the Deployment. Example value: 20Gi")
		cmd.Flags().StringVar(&developmentMode, "development-mode", "", "Whether the Deployment is for development only. If 'disable', the Deployment can be considered production for the purposes of support case priority, but development-only features such as hibernation will not be available. You can't update this value to 'enable' for existing non-development Deployments")
		cmd.Flags().StringVar(&deleteProtection, "delete-protection", "", "Whether the Deployment is protected from deletion until protection is disabled: enable or disable")
		cmd.Flags().StringVar(&flagAllowedIPAddressRanges, "allowed-ip-address-ranges", "", "A comma-separated list of allowed IP address ranges for the Deployment. By default, there's no IP restriction. Example: 203.0.113.0/24,198.51.100.42/32")
		cmd.Flags().StringVar(&flagTaskLogBucket, "task-log-bucket", "", "The bucket to use for storing task logs. Example: s3://my-bucket/airflow-logs")
		cmd.Flags().StringVar(&flagTaskLogURLPattern, "task-log-url-pattern", "", "The URL pattern to use for accessing task logs. Example: dag_id={{ ti.dag_id }}/run_id={{ ti.run_id }}/task_id={{ ti.task_id }}/{% if ti.map_index >= 0 %}map_index={{ ti.map_index }}/{% endif %}attempt={{ try_number|default(ti.try_number) }}/{{ ti.id }}.log")
	} else {
		cmd.Flags().IntVar(&updateSchedulerAU, "scheduler-au", 0, "The Deployment's Scheduler resources in AUs")
		cmd.Flags().IntVar(&updateSchedulerReplicas, "scheduler-replicas", 0, "The number of Scheduler replicas for the Deployment")
	}
	cliout.AddOutputFlag(cmd, &deploymentOutput)
	return cmd
}

func newDeploymentDeleteCmd(out io.Writer) *cobra.Command {
	cmd := cliout.Args(&cobra.Command{
		Use:     "delete",
		Aliases: []string{"rm"},
		Short:   "Delete an Astro Deployment",
		Long:    "Permanently delete a Deployment and all of its data including Dags, task logs, Airflow metadata, environment variables, connections, API tokens, and alerts. Running tasks are terminated without waiting. Cluster resources are deallocated asynchronously. This action cannot be undone.",
		Example: `  # Delete a Deployment
  astro deployment delete <DEPLOYMENT_ID>

  # Delete one by name, without asking for confirmation
  astro deployment delete --deployment my-deployment --yes`,
		RunE: func(cmd *cobra.Command, args []string) error { return deploymentDelete(cmd, args, out) },
	}, cliout.Optional("DEPLOYMENT_ID"))
	cmd.Flags().BoolVarP(&forceDelete, "yes", "y", false, "Don't ask for confirmation before deleting the Deployment")
	addDeploymentFlag(cmd.Flags(), "Deployment to delete: a link name from pyproject.toml, a Deployment id, or a Deployment name", deploymentTargets{name: &deploymentName}, oneXDeploymentName)
	addDeploymentWorkspaceFlag(cmd.Flags())
	cliout.AddOutputFlag(cmd, &deploymentOutput)
	return cmd
}

func newDeploymentVariableRootCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "variable",
		Aliases: []string{"var", "variables"},
		Short:   "Manage Deployment environment variables",
		Long: `Manage environment variables stored on the Deployment record. These variables can be used in Dags or to customize your Airflow environment.

For variables shared across deployments or scoped to a workspace, see 'astro env variable'.`,
	}
	cliout.AddOutputFlag(cmd, &deploymentVariableOutput)
	addDeploymentWorkspaceFlag(cmd.PersistentFlags())
	cmd.AddCommand(
		newDeploymentVariableListCmd(out),
		newDeploymentVariableCreateCmd(out),
		newDeploymentVariableUpdateCmd(out),
	)
	return cmd
}

func newDeploymentVariableListCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "list",
		Short:   "List a Deployment's variables",
		Long:    "List the keys and values for a Deployment's variables and save them to an environment file",
		Example: deploymentVariableListExample,
		RunE: func(cmd *cobra.Command, args []string) error {
			return deploymentVariableList(cmd, args, out)
		},
	}
	cmd.Flags().StringVar(&variableKey, "key", "", "Specify a key to find a specific variable")
	cmd.Flags().BoolVar(&useEnvFile, "save", false, "Save Deployment variables to an environment file")
	cmd.Flags().StringVar(&envFile, "env", ".env", "Location of the file to save environment variables to")
	addDeploymentFlag(cmd.Flags(), "Deployment to list variables for: a link name from pyproject.toml, a Deployment id, or a Deployment name", deploymentTargets{id: &deploymentID, name: &deploymentName}, oneXDeploymentID, oneXDeploymentName)

	return cmd
}

//nolint:dupl // the duplication is acceptable here
func newDeploymentVariableCreateCmd(out io.Writer) *cobra.Command {
	cmd := cliout.Args(&cobra.Command{
		Use:     "create",
		Short:   "Create Deployment-level environment variables",
		Long:    "Create Deployment-level environment variables by supplying either KEY=VALUE pairs or an environment file with a list of keys and values",
		Example: deploymentVariableCreateExample,
		RunE: func(cmd *cobra.Command, args []string) error {
			return deploymentVariableCreate(cmd, args, out)
		},
	}, cliout.Arg{Name: "KEY_VALUE", Optional: true, Repeated: true})
	cmd.Flags().StringVar(&variableKey, "key", "", "Key for the new variable")
	cmd.Flags().StringVar(&variableValue, "value", "", "Value for the new variable")
	cmd.Flags().BoolVar(&useEnvFile, "load", false, "Create environment variables loaded from an environment file")
	cmd.Flags().BoolVar(&makeSecret, "secret", false, "Set the new environment variables as secrets")
	cmd.Flags().StringVar(&envFile, "env", ".env", "Location of file to load environment variables from")
	_ = cmd.Flags().MarkHidden("key")   //nolint:errcheck // the flag is defined just above; this only errors on an unknown flag name
	_ = cmd.Flags().MarkHidden("value") //nolint:errcheck // the flag is defined just above; this only errors on an unknown flag name
	addDeploymentFlag(cmd.Flags(), "Deployment to create variables for: a link name from pyproject.toml, a Deployment id, or a Deployment name", deploymentTargets{id: &deploymentID, name: &deploymentName}, oneXDeploymentID, oneXDeploymentName)

	return cmd
}

//nolint:dupl // the duplication is acceptable here
func newDeploymentVariableUpdateCmd(out io.Writer) *cobra.Command {
	cmd := cliout.Args(&cobra.Command{
		Use:     "update",
		Short:   "Update Deployment-level environment variables",
		Long:    "Update Deployment-level environment variables by supplying either KEY=VALUE pairs or an environment file with a list of keys and values, variables that don't already exist will be created",
		Example: deploymentVariableUpdateExample,
		RunE: func(cmd *cobra.Command, args []string) error {
			return deploymentVariableUpdate(cmd, args, out)
		},
	}, cliout.Arg{Name: "KEY_VALUE", Optional: true, Repeated: true})
	cmd.Flags().StringVar(&variableKey, "key", "", "Key of the variable to update")
	cmd.Flags().StringVar(&variableValue, "value", "", "Value of the variable to update")
	cmd.Flags().BoolVar(&useEnvFile, "load", false, "Update environment variables loaded from an environment file")
	cmd.Flags().BoolVar(&makeSecret, "secret", false, "Set updated environment variables as secrets")
	cmd.Flags().StringVar(&envFile, "env", ".env", "Location of file to load environment variables to update from")
	_ = cmd.Flags().MarkHidden("key")   //nolint:errcheck // the flag is defined just above; this only errors on an unknown flag name
	_ = cmd.Flags().MarkHidden("value") //nolint:errcheck // the flag is defined just above; this only errors on an unknown flag name
	addDeploymentFlag(cmd.Flags(), "Deployment to update variables for: a link name from pyproject.toml, a Deployment id, or a Deployment name", deploymentTargets{id: &deploymentID, name: &deploymentName}, oneXDeploymentID, oneXDeploymentName)

	return cmd
}

//nolint:dupl // the duplication is acceptable here
func newDeploymentHibernateCmd(out io.Writer) *cobra.Command {
	cmd := cliout.Args(&cobra.Command{
		Use:     "hibernate",
		Aliases: []string{"hb"},
		Short:   "Hibernate an Astro development Deployment",
		Long:    "Hibernate an Astro development Deployment for a set amount of time. Overrides any existing hibernation schedule and sets the Deployment to hibernate for a specific duration or until a specific time. Use the '--remove-override' flag to remove any existing override and resume the regular hibernation schedule.",
		Example: `  # Hibernate a development Deployment until you wake it up
  astro deployment hibernate <DEPLOYMENT_ID>

  # Hibernate it for two and a half hours
  astro deployment hibernate <DEPLOYMENT_ID> --for 2h30m

  # Go back to its regular hibernation schedule
  astro deployment hibernate <DEPLOYMENT_ID> --remove-override`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return deploymentOverrideHibernation(cmd, args, out, true)
		},
	}, cliout.Optional("DEPLOYMENT_ID"))
	addDeploymentFlag(cmd.Flags(), "Deployment to hibernate: a link name from pyproject.toml, a Deployment id, or a Deployment name", deploymentTargets{name: &deploymentName, withhold: true}, oneXDeploymentName)
	addDeploymentWorkspaceFlag(cmd.Flags())
	cmd.Flags().StringVar(&until, "until", "", "Specify the hibernation period using an end date and time. Example value: 2021-01-01T00:00:00Z")
	cmd.Flags().StringVar(&forDuration, "for", "", "Specify the hibernation period using a duration. Example value: 1h30m")
	cmd.Flags().BoolVar(&removeOverride, "remove-override", false, "Remove any existing override and resume regular hibernation schedule")
	cmd.Flags().BoolVarP(&forceOverride, "yes", "y", false, "Don't ask for confirmation before hibernating the Deployment")
	cmd.Flags().BoolVar(&waitForStatus, "wait", false, "Wait for the Deployment to hibernate before ending the command")
	cmd.Flags().DurationVar(&waitTimeForDeployment, "wait-time", deploymentWaitTime, "Wait time for the Deployment to hibernate before ending the command. Can only be used with --wait=true")
	cmd.MarkFlagsMutuallyExclusive("until", "for", "remove-override")
	cmd.MarkFlagsMutuallyExclusive("wait", "remove-override")
	cliout.AddOutputFlag(cmd, &deploymentOutput)
	return cmd
}

//nolint:dupl // the duplication is acceptable here
func newDeploymentWakeUpCmd(out io.Writer) *cobra.Command {
	cmd := cliout.Args(&cobra.Command{
		Use:     "wake-up",
		Aliases: []string{"wu"},
		Short:   "Wake up an Astro development Deployment",
		Long:    "Wake up an Astro development Deployment from hibernation. Overrides any existing hibernation schedule and sets the Deployment to run for a specific duration or until a specific time. Use the '--remove-override' flag to remove any existing override and resume the regular hibernation schedule.",
		Example: `  # Wake up a hibernating Deployment until you hibernate it
  astro deployment wake-up <DEPLOYMENT_ID>

  # Keep it awake for four hours, and wait until it is healthy
  astro deployment wake-up <DEPLOYMENT_ID> --for 4h --wait

  # Go back to its regular hibernation schedule
  astro deployment wake-up <DEPLOYMENT_ID> --remove-override`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return deploymentOverrideHibernation(cmd, args, out, false)
		},
	}, cliout.Optional("DEPLOYMENT_ID"))
	addDeploymentFlag(cmd.Flags(), "Deployment to wake up: a link name from pyproject.toml, a Deployment id, or a Deployment name", deploymentTargets{name: &deploymentName, withhold: true}, oneXDeploymentName)
	addDeploymentWorkspaceFlag(cmd.Flags())
	cmd.Flags().StringVar(&until, "until", "", "Specify the awake period using an end date. Example value: 2021-01-01T00:00:00Z")
	cmd.Flags().StringVar(&forDuration, "for", "", "Specify the awake period using a duration. Example value: 1h30m")
	cmd.Flags().BoolVar(&removeOverride, "remove-override", false, "Remove any existing override and resume the regular hibernation schedule")
	cmd.Flags().BoolVarP(&forceOverride, "yes", "y", false, "Don't ask for confirmation before waking up the Deployment")
	cmd.Flags().BoolVar(&waitForStatus, "wait", false, "Wait for the Deployment to become healthy before ending the command")
	cmd.Flags().DurationVar(&waitTimeForDeployment, "wait-time", deploymentWaitTime, "Wait time for the Deployment to become healthy before ending the command. Can only be used with --wait=true")
	cmd.MarkFlagsMutuallyExclusive("until", "for", "remove-override")
	cmd.MarkFlagsMutuallyExclusive("wait", "remove-override")
	cliout.AddOutputFlag(cmd, &deploymentOutput)
	return cmd
}

func newDeploymentOpenCmd(out io.Writer) *cobra.Command {
	cmd := cliout.Args(&cobra.Command{
		Use:   "open",
		Short: "Open a Deployment's Airflow UI in your browser",
		Long:  "Open the Airflow UI of an Astro Deployment in your default browser. The CLI always prints the Airflow UI URL, and opens nothing with --no-open, under --output json, in CI, over SSH, or when there is no terminal. Under --output json the result carries the URL.",
		Example: `  # Open a Deployment's Airflow UI
  astro deployment open <DEPLOYMENT_ID>

  # Open it by name
  astro deployment open --deployment my-deployment

  # Print its Airflow UI URL for a script
  astro deployment open <DEPLOYMENT_ID> --output json`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return deploymentOpen(cmd, args, out)
		},
	}, cliout.Optional("DEPLOYMENT_ID"))
	addDeploymentFlag(cmd.Flags(), "Deployment whose Airflow UI to open: a link name from pyproject.toml, a Deployment id, or a Deployment name", deploymentTargets{name: &deploymentName}, oneXDeploymentName)
	addDeploymentWorkspaceFlag(cmd.Flags())
	cmd.Flags().BoolVar(&deploymentNoOpen, "no-open", false, "Print the Airflow UI URL without opening the browser")
	cliout.AddOutputFlag(cmd, &deploymentOutput)
	return cmd
}

func deploymentList(cmd *cobra.Command, out io.Writer, limit int) error {
	// --all lists every workspace's, so it needs no workspace: an org-scoped
	// token has none to find.
	ws := ""
	if !allDeployments {
		var err error
		if ws, err = coalesceWorkspace(cmd); err != nil {
			return wrapWorkspaceErr(err, "could not find a valid Workspace")
		}
	}

	return deployment.ListWithFormat(cmd.Context(), ws, allDeployments, limit, astroV1Client, cliout.Renderer{Format: deploymentListOutput, Out: out, Err: cmd.ErrOrStderr()})
}

func deploymentLogs(cmd *cobra.Command, args []string, out io.Writer) error {
	if err := checkListLimit(cmd, "log-count", logCount); err != nil {
		return err
	}
	// Get release name from args, if passed
	if len(args) > 0 {
		deploymentID = args[0]
	}

	ws, client, err := deploymentWorkspace(cmd, argOrID(args), "could not find a valid Workspace")
	if err != nil {
		return err
	}
	logServer := logWebserver || logApiserver

	res, err := deployment.Logs(deploymentID, ws, deploymentName, logsKeyword, logServer, logScheduler, logTriggerer, logWorkers, logDagProcessor, logComponents, warnLogs, errorLogs, infoLogs, logCount, client)
	if err != nil {
		return err
	}
	return emitLogs(cmd, cliout.Renderer{Format: deploymentLogsOutput, Out: out, Err: cmd.ErrOrStderr()}, res)
}

func deploymentCreate(cmd *cobra.Command, _ []string, out io.Writer) error { //nolint:gocognit,gocyclo // v1 complexity, refactor tracked separately
	format := deploymentOutput
	// The create prints its progress (the Workspace, a picker, the wait) to
	// bare stdout; under json that is a note, not the result.
	defer strayStdoutToStderr(format)()
	if cmd.Flags().Changed("clone") {
		return deploymentClone(cmd, out, format)
	}
	if err := normalizeSchedulerSizeFlag(); err != nil {
		return err
	}
	// Find Workspace ID
	ws, err := coalesceWorkspace(cmd)
	if err != nil {
		return wrapWorkspaceErr(err, "could not find a valid Workspace")
	}
	workspaceID = ws

	// Get latest runtime version
	if runtimeVersion == "" {
		airflowVersionClient := airflowversions.NewClient(httpClient, false, false)
		runtimeVersion, err = airflowversions.GetDefaultImageTag(airflowVersionClient, "", "", false)
		if err != nil {
			return err
		}
	}

	// set default executor if none was specified
	if executor == "" {
		if airflowversions.IsAirflow3(runtimeVersion) {
			executor = deployment.AstroExecutor
		} else {
			executor = deployment.CeleryExecutor
		}
	}

	// check if executor is valid
	if !deployment.IsValidExecutor(executor, runtimeVersion, deploymentType) {
		return fmt.Errorf("%s is %w for runtime version %s deployment type %s", executor, errInvalidExecutor, runtimeVersion, deploymentType)
	}

	if highAvailability != "" && !(highAvailability == enable || highAvailability == disable) {
		return errors.New("invalid --high-availability value")
	}
	if developmentMode != "" && !(developmentMode == enable || developmentMode == disable) {
		return errors.New("invalid --development-mode value")
	}
	if deleteProtection != "" && !(deleteProtection == enable || deleteProtection == disable) {
		return errors.New("invalid --delete-protection value")
	}
	if organization.IsOrgHosted() && !(deploymentType == standard || deploymentType == dedicated || deploymentType == hostedStandard || deploymentType == hostedShared || deploymentType == hostedDedicated) {
		return errors.New("invalid --type value")
	}
	if cicdEnforcement != "" && !(cicdEnforcement == enable || cicdEnforcement == disable) {
		return errors.New("invalid --cicd-enforcement value")
	}
	if organization.IsOrgHosted() && clusterID != "" && (deploymentType == standard || deploymentType == hostedStandard || deploymentType == hostedShared) {
		return errors.New("flag --cluster-id cannot be used to create a standard deployment. If you want to create a dedicated deployment, use --type dedicated along with --cluster-id")
	}
	if cmd.Flags().Changed("allowed-ip-address-ranges") {
		if !flagRemoteExecutionEnabled {
			return errors.New("flag --allowed-ip-address-ranges cannot be used when remote execution is disabled")
		}
		allowedIPAddressRanges = fromCsv(flagAllowedIPAddressRanges)
	}
	if cmd.Flags().Changed("task-log-bucket") {
		if !flagRemoteExecutionEnabled {
			return errors.New("flag --task-log-bucket cannot be used when remote execution is disabled")
		}
		taskLogBucket = &flagTaskLogBucket
	}
	if cmd.Flags().Changed("task-log-url-pattern") {
		if !flagRemoteExecutionEnabled {
			return errors.New("flag --task-log-url-pattern cannot be used when remote execution is disabled")
		}
		taskLogURLPattern = &flagTaskLogURLPattern
	}

	if cmd.Flags().Changed("wait-time") && !waitForStatus {
		return cliout.Usage(errors.New("cannot use --wait-time with --wait=false"))
	}

	var coreDeploymentType astrov1.DeploymentType
	if deploymentType == standard || deploymentType == hostedStandard || deploymentType == hostedShared {
		coreDeploymentType = astrov1.DeploymentTypeSTANDARD
	}
	if deploymentType == dedicated || deploymentType == hostedDedicated {
		coreDeploymentType = astrov1.DeploymentTypeDEDICATED
	}

	if !organization.IsOrgHosted() {
		coreDeploymentType = astrov1.DeploymentTypeHYBRID
	}
	if dagDeploy != "" && !(dagDeploy == enable || dagDeploy == disable) {
		return errors.New("invalid --dag-deploy value")
	}
	if dagDeploy == "" {
		if organization.IsOrgHosted() && !flagRemoteExecutionEnabled {
			dagDeploy = enable
		} else {
			dagDeploy = disable
		}
	}

	// validate cloudProvider
	if cloudProvider != "" {
		if !isValidCloudProvider(astrov1.ClusterCloudProvider(strings.ToUpper(cloudProvider))) {
			return fmt.Errorf("%s is %w", cloudProvider, errInvalidCloudProvider)
		}
	}
	d, err := deployment.Create(cmd.Context(), label, workspaceID, description, clusterID, runtimeVersion, dagDeploy, executor, cloudProvider, region, schedulerSize, highAvailability, developmentMode, deleteProtection, cicdEnforcement, defaultTaskPodCPU, defaultTaskPodMemory, resourceQuotaCPU, resourceQuotaMemory, workloadIdentity, coreDeploymentType, schedulerAU, schedulerReplicas, flagRemoteExecutionEnabled, allowedIPAddressRanges, taskLogBucket, taskLogURLPattern, astroV1Client, waitForStatus, waitTimeForDeployment, cmd.ErrOrStderr())
	if d.Id == "" {
		return err
	}
	// The Deployment exists even when the --wait for it failed, so it is
	// published either way.
	r := cliout.Renderer{Format: format, Out: out, Err: cmd.ErrOrStderr()}
	if emitErr := emitDeployment(cmd.Context(), r, &d, func(w io.Writer) error { return deployment.WriteCreated(w, workspaceID, &d) }); emitErr != nil {
		if err != nil {
			return err
		}
		return emitErr
	}
	return failedAfterResult(cmd, format, err)
}

func deploymentUpdate(cmd *cobra.Command, args []string, out io.Writer) error {
	// The update prints its warnings and notes to bare stdout; under json
	// they are notes, not the result.
	defer strayStdoutToStderr(deploymentOutput)()
	if err := normalizeSchedulerSizeFlag(); err != nil {
		return err
	}
	// Find Workspace ID
	ws, client, err := deploymentWorkspace(cmd, argOrID(args), "could not find a valid Workspace")
	if err != nil {
		return err
	}

	// check if executor is valid
	if executor != "" && !deployment.IsValidExecutor(executor, runtimeVersion, deploymentType) {
		return fmt.Errorf("%s is %w", executor, errInvalidExecutor)
	}
	if dagDeploy != "" && !(dagDeploy == enable || dagDeploy == disable) {
		return errors.New("invalid --dag-deploy value")
	}

	if highAvailability != "" && !(highAvailability == enable || highAvailability == disable) {
		return errors.New("invalid --high-availability value")
	}
	if developmentMode != "" && !(developmentMode == enable || developmentMode == disable) {
		return errors.New("invalid --development-mode value")
	}
	if deleteProtection != "" && !(deleteProtection == enable || deleteProtection == disable) {
		return errors.New("invalid --delete-protection value")
	}
	if cicdEnforcement != "" && !(cicdEnforcement == enable || cicdEnforcement == disable) {
		return errors.New("invalid --cicd-enforcement value")
	}
	if cmd.Flags().Changed("allowed-ip-address-ranges") {
		allowedIPAddressRanges = fromCsv(flagAllowedIPAddressRanges)
	}
	if cmd.Flags().Changed("task-log-bucket") {
		taskLogBucket = &flagTaskLogBucket
	}
	if cmd.Flags().Changed("task-log-url-pattern") {
		taskLogURLPattern = &flagTaskLogURLPattern
	}

	// Get release name from args, if passed
	if len(args) > 0 {
		deploymentID = args[0]
	}

	res, err := deployment.Update(deploymentID, label, ws, description, deploymentName, dagDeploy, executor, schedulerSize, highAvailability, developmentMode, deleteProtection, cicdEnforcement, defaultTaskPodCPU, defaultTaskPodMemory, resourceQuotaCPU, resourceQuotaMemory, workloadIdentity, updateSchedulerAU, updateSchedulerReplicas, []astrov1.WorkerQueueRequest{}, []astrov1.HybridWorkerQueueRequest{}, []astrov1.DeploymentEnvironmentVariableRequest{}, allowedIPAddressRanges, taskLogBucket, taskLogURLPattern, forceUpdate, client, cmd.ErrOrStderr())
	if err != nil {
		return err
	}
	return emitUpdated(cmd.Context(), cliout.Renderer{Format: deploymentOutput, Out: out, Err: cmd.ErrOrStderr()}, &res)
}

// normalizeSchedulerSizeFlag refuses a --scheduler-size that is not a size,
// before anything is asked of the API, and lowercases one that is. Create
// and Update match the lowercase spelling and send no size for anything
// else, so --scheduler-size extra-large used to succeed having set nothing.
func normalizeSchedulerSizeFlag() error {
	if schedulerSize == "" {
		return nil
	}
	size, ok := deployment.NormalizeSchedulerSize(schedulerSize)
	if !ok {
		return cliout.Usage(fmt.Errorf("invalid --scheduler-size %q: use one of %s", schedulerSize, strings.Join(deployment.SchedulerSizes, ", ")))
	}
	schedulerSize = size
	return nil
}

func deploymentDelete(cmd *cobra.Command, args []string, out io.Writer) error {
	defer strayStdoutToStderr(deploymentOutput)()
	ws, client, err := deploymentWorkspace(cmd, argOrID(args), "could not find a valid Workspace")
	if err != nil {
		return err
	}

	// Get release name from args, if passed
	if len(args) > 0 {
		deploymentID = args[0]
	}

	removal, err := deployment.Delete(deploymentID, ws, deploymentName, forceDelete, client)
	if err != nil {
		return err
	}
	return emitRemoval(cliout.Renderer{Format: deploymentOutput, Out: out, Err: cmd.ErrOrStderr()}, removal)
}

func deploymentVariableList(cmd *cobra.Command, _ []string, out io.Writer) error {
	defer strayStdoutToStderr(deploymentVariableOutput)()

	ws, client, err := deploymentWorkspace(cmd, deploymentID, "could not find a valid Workspace")
	if err != nil {
		return err
	}

	vars, err := deployment.VariableList(deploymentID, variableKey, ws, envFile, deploymentName, useEnvFile, client)
	if err != nil {
		return err
	}
	return emitVariableList(cmd, cliout.Renderer{Format: deploymentVariableOutput, Out: out, Err: cmd.ErrOrStderr()}, vars)
}

func deploymentVariableCreate(cmd *cobra.Command, args []string, out io.Writer) error {
	return deploymentVariableModify(cmd, args, out, false, "could not find a valid Workspace")
}

func deploymentVariableUpdate(cmd *cobra.Command, args []string, out io.Writer) error {
	return deploymentVariableModify(cmd, args, out, true, "could not find a valid Workspace")
}

// deploymentVariableModify is create and update, which differ only in whether
// an existing key takes the new value, and in the capital of their workspace
// error, which is kept as it was.
func deploymentVariableModify(cmd *cobra.Command, args []string, out io.Writer, update bool, wsErr string) error {
	defer strayStdoutToStderr(deploymentVariableOutput)()

	ws, client, err := deploymentWorkspace(cmd, deploymentID, wsErr)
	if err != nil {
		return err
	}

	res, err := deployment.VariableModify(cmd.Context(), deploymentID, variableKey, variableValue, ws, envFile,
		deploymentName, args, useEnvFile, makeSecret, update, client)
	if err != nil {
		return err
	}
	return emitVariableModify(cliout.Renderer{Format: deploymentVariableOutput, Out: out, Err: cmd.ErrOrStderr()}, res)
}

// openDeploymentUI opens a Deployment's Airflow UI; tests replace it.
var openDeploymentUI = deployment.OpenInBrowser

func deploymentOpen(cmd *cobra.Command, args []string, out io.Writer) error {
	ws, client, err := deploymentWorkspace(cmd, argOrID(args), "could not find a valid Workspace")
	if err != nil {
		return err
	}
	if len(args) > 0 {
		deploymentID = args[0]
	}

	res, err := deployment.UI(ws, deploymentID, deploymentName, client)
	if err != nil {
		return err
	}
	// A person at a terminal is shown the UI in a browser; a run under json,
	// in CI or over SSH, or with --no-open, reads its url from the result or
	// the line instead.
	attempted := deploymentOutput == cliout.FormatText && !deploymentNoOpen && input.CanOpenBrowser()
	opened := attempted && openDeploymentUI(res.URL)
	return emitDeploymentUI(cliout.Renderer{Format: deploymentOutput, Out: out, Err: cmd.ErrOrStderr()}, res, uiOpening{attempted: attempted, opened: opened})
}

func deploymentOverrideHibernation(cmd *cobra.Command, args []string, out io.Writer, isHibernating bool) error {
	format := deploymentOutput
	// The --wait prints its progress to bare stdout; under json that is a
	// note, not the result.
	defer strayStdoutToStderr(format)()
	ws, client, err := deploymentWorkspace(cmd, argOrID(args), "could not find a valid Workspace")
	if err != nil {
		return err
	}

	// Get deploymentId from args, if passed
	if len(args) > 0 {
		deploymentID = args[0]
	}

	if cmd.Flags().Changed("wait-time") && !waitForStatus {
		return cliout.Usage(errors.New("cannot use --wait-time with --wait=false"))
	}

	r := cliout.Renderer{Format: format, Out: out, Err: cmd.ErrOrStderr()}
	action := "wake up"
	if isHibernating {
		action = "hibernate"
	}

	if removeOverride {
		res, err := deployment.DeleteDeploymentHibernationOverride(deploymentID, ws, deploymentName, forceOverride, client)
		if err != nil {
			return err
		}
		return emitHibernation(r, res, action)
	}

	overrideUntil, err := getOverrideUntil(until, forDuration)
	if err != nil {
		return err
	}

	res, err := deployment.UpdateDeploymentHibernationOverride(deploymentID, ws, deploymentName, isHibernating, overrideUntil, forceOverride, client)
	if err != nil {
		return err
	}
	// The override is set, and said so, before the wait for it starts.
	if err := emitHibernation(r, res, action); err != nil {
		return err
	}
	if !waitForStatus {
		return nil
	}
	return failedAfterResult(cmd, format, deployment.WaitForHibernationOverride(cmd.Context(), cmd.ErrOrStderr(), res.DeploymentID, isHibernating, waitTimeForDeployment, astroV1Client))
}

// isValidCloudProvider returns true for valid CloudProvider values and false if not.
func isValidCloudProvider(cloudProvider astrov1.ClusterCloudProvider) bool {
	return cloudProvider == astrov1.ClusterCloudProviderGCP || cloudProvider == astrov1.ClusterCloudProviderAWS || cloudProvider == astrov1.ClusterCloudProviderAZURE
}

func addDeploymentUser(ctx context.Context, args []string, out, errOut io.Writer) error {
	if deploymentID == "" {
		return errRequiredFlag("deployment", "astro deployment list")
	}
	var email string

	// if an email was provided in the args we use it
	if len(args) > 0 {
		// make sure the email is lowercase
		email = strings.ToLower(args[0])
	}

	if email == "" {
		if err := mayPick("a user", userEmailAnswer); err != nil {
			return err
		}
	}
	u, err := user.AddDeploymentUser(ctx, email, addDeploymentRole, deploymentID, astroV1Client)
	if err != nil {
		return err
	}
	return renderLines(deploymentUserOutput, out, errOut, &u, fmt.Sprintf("Added user %s to the Deployment with role %s", u.Email, u.DeploymentRole))
}

func listDeploymentUser(ctx context.Context, out, errOut io.Writer, limit int) error {
	if deploymentID == "" {
		return errRequiredFlag("deployment", "astro deployment list")
	}

	return user.ListDeploymentUsersWithFormat(ctx, astroV1Client, deploymentID, limit, cliout.Renderer{Format: deploymentUserOutput, Out: out, Err: errOut})
}

func updateDeploymentUser(ctx context.Context, args []string, out, errOut io.Writer) error {
	if deploymentID == "" {
		return errRequiredFlag("deployment", "astro deployment list")
	}
	var email string

	// if an email was provided in the args we use it
	if len(args) > 0 {
		// make sure the email is lowercase
		email = strings.ToLower(args[0])
	}

	if updateDeploymentRole == "" {
		// no role was provided so ask the user for it
		answer, err := input.Text("Enter a user Deployment role or custom role name to update user: ", input.AnsweredBy("--role"))
		if err != nil {
			return err
		}
		updateDeploymentRole = answer
	}

	if email == "" {
		if err := mayPick("a user", userEmailAnswer); err != nil {
			return err
		}
	}
	u, err := user.UpdateDeploymentUserRole(ctx, email, updateDeploymentRole, deploymentID, astroV1Client)
	if err != nil {
		return err
	}
	return renderLines(deploymentUserOutput, out, errOut, &u, fmt.Sprintf("Updated Deployment user %s to %s", u.Email, u.DeploymentRole))
}

func removeDeploymentUser(ctx context.Context, args []string, out, errOut io.Writer) error {
	if deploymentID == "" {
		return errRequiredFlag("deployment", "astro deployment list")
	}
	var email string

	// if an email was provided in the args we use it
	if len(args) > 0 {
		// make sure the email is lowercase
		email = strings.ToLower(args[0])
	}

	if email == "" {
		if err := mayPick("a user", userEmailAnswer); err != nil {
			return err
		}
	}
	r, err := user.RemoveDeploymentUser(ctx, email, deploymentID, astroV1Client)
	if err != nil {
		return err
	}
	return renderLines(deploymentUserOutput, out, errOut, &r, fmt.Sprintf("Removed user %s from the Deployment", r.Email))
}

func newDeploymentTokenRootCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "token",
		Aliases: []string{"to"},
		Short:   "Manage tokens in your Astro Deployment",
		Long:    "Manage tokens in your Astro Deployment.",
	}
	cmd.SetOut(out)
	deleteCmd := newDeploymentTokenDeleteCmd(out)
	cmd.AddCommand(
		newDeploymentTokenListCmd(out),
		newDeploymentTokenCreateCmd(out),
		newDeploymentTokenUpdateCmd(out),
		newDeploymentTokenRotateCmd(out),
		deleteCmd,
		newDeploymentTokenAddCmd(out),
		newDeploymentTokenRemoveCmd(out),
		deprecatedTokenGroup(newWorkspaceTokenManageCmd(out), "Workspace"),
		deprecatedTokenGroup(newOrgTokenManageCmd(out), "Organization"),
	)
	cmd.AddCommand(cliout.RemovedAlias("de", deleteCmd))
	addDeploymentFlag(cmd.PersistentFlags(), "Deployment whose tokens you'd like to manage: a Deployment id, or a link name from pyproject.toml. Run 'astro deployment list' to find valid IDs", deploymentTargets{id: &deploymentID}, oneXDeploymentID)
	cliout.AddOutputFlag(cmd, &deploymentTokenOutput)
	return cmd
}

func newDeploymentTokenListCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List all the API tokens in an Astro Deployment",
		Long:    "List all API tokens with a role in a Deployment, including Deployment-scoped tokens and any Organization or Workspace tokens that have been granted a Deployment role.",
		Example: `  # List the API tokens with a role in a Deployment
  astro deployment token list --deployment <DEPLOYMENT_ID>`,
	}
	addOneXWorkspaceIDNoOp(cmd.Flags())
	addListLimit(cmd, "API tokens", "", func(cmd *cobra.Command, limit int) error {
		return listDeploymentToken(cmd.Context(), out, cmd.ErrOrStderr(), limit)
	})
	return cmd
}

func newDeploymentTokenCreateCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "create",
		Aliases: []string{"cr"},
		Short:   "Create an API token in an Astro Deployment",
		Long:    "Create a Deployment-scoped API token. The token value is displayed only once at creation and cannot be retrieved later; store it securely. Stdout holds only the token, so a script can capture it. Use --expiration to set a TTL in days (default: no expiration).",
		Example: `  # Create an admin token for a Deployment
  astro deployment token create --name my-token --role DEPLOYMENT_ADMIN --deployment <DEPLOYMENT_ID>

  # Create one that expires in 30 days
  astro deployment token create --name my-token --role DEPLOYMENT_ADMIN \
    --deployment <DEPLOYMENT_ID> --expiration 30`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return createDeploymentToken(out, cmd.ErrOrStderr())
		},
	}
	cmd.Flags().StringVarP(&tokenName, "name", "n", "", "The token's name. If the name contains a space, specify the entire name within quotes \"\" ")
	addInertCleanOutputFlag(cmd)
	cmd.Flags().StringVar(&tokenDescription, "description", "", "Description of the token. If the description contains a space, specify the entire description within quotes \"\"")
	cmd.Flags().StringVar(&tokenRole, "role", "", "The role for the "+
		"token. Possible values are DEPLOYMENT_ADMIN or a custom role name")
	cmd.Flags().IntVar(&tokenExpiration, "expiration", 0, "Days until the token expires, from 1 to 3650 (default: it never expires)")
	// 1.x gave -d to --description on create and update, so --deployment takes no -d
	// here: it shadows the group's, which has one, and a script's -d is refused.
	addDeploymentFlag(cmd.Flags(), "Deployment whose tokens you'd like to manage: a Deployment id, or a link name from pyproject.toml. Run 'astro deployment list' to find valid IDs", deploymentTargets{id: &deploymentID, withhold: true}, oneXDeploymentID)
	addOneXWorkspaceIDNoOp(cmd.Flags())
	return cmd
}

func newDeploymentTokenUpdateCmd(out io.Writer) *cobra.Command {
	cmd := cliout.Args(&cobra.Command{
		Use:     "update",
		Aliases: []string{"up"},
		Short:   "Update a Deployment, Workspace or Organization API token in a Deployment",
		Long:    "Update an API token that has a role on a Deployment. A Deployment token can change its name, description and role. A Workspace or Organization token can change only its role on this Deployment: its name and description are changed where the token lives. Identify the token by its ID (positional argument) or current name (--name). Only what you pass changes: without --role the token keeps its role, and a --role the token already holds is refused before anything changes.",
		Example: `  # Rename a Deployment token
  astro deployment token update <TOKEN_ID> --deployment <DEPLOYMENT_ID> --new-name my-new-token-name

  # Change a token's role
  astro deployment token update <TOKEN_ID> --deployment <DEPLOYMENT_ID> --role DEPLOYMENT_ADMIN

  # Change the role a Workspace or Organization token has on the Deployment
  astro deployment token update --name my-ws-token --deployment <DEPLOYMENT_ID> \
    --role DEPLOYMENT_MEMBER`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return updateDeploymentToken(cmd.Context(), args, out, cmd.ErrOrStderr())
		},
	}, cliout.Optional("TOKEN_ID"))
	cmd.Flags().StringVar(&name, "name", "", "The current name of the token. If the name contains a space, specify the entire name within quotes \"\" ")
	cmd.Flags().StringVar(&tokenName, "new-name", "", "The token's new name. If the name contains a space, specify the entire name within quotes \"\" ")
	cmd.Flags().StringVar(&tokenDescription, "description", "", "Updated description of the token. If the description contains a space, specify the entire description in quotes \"\"")
	cmd.Flags().StringVar(&deploymentTokenUpdateRole, "role", "", "The new role for the "+
		"token. Possible values are DEPLOYMENT_ADMIN or a custom role name. Without it, the token keeps its role")
	// 1.x gave -d to --description on create and update, so --deployment takes no -d
	// here: it shadows the group's, which has one, and a script's -d is refused.
	addDeploymentFlag(cmd.Flags(), "Deployment whose tokens you'd like to manage: a Deployment id, or a link name from pyproject.toml. Run 'astro deployment list' to find valid IDs", deploymentTargets{id: &deploymentID, withhold: true}, oneXDeploymentID)
	addOneXWorkspaceIDNoOp(cmd.Flags())
	return cmd
}

func newDeploymentTokenRotateCmd(out io.Writer) *cobra.Command {
	cmd := cliout.Args(&cobra.Command{
		Use:     "rotate",
		Aliases: []string{"ro"},
		Short:   "Rotate a Deployment API token",
		Long:    "Rotate a Deployment API token, generating a new token value and invalidating the old one. The new value is displayed only once. You can only rotate Deployment-scoped tokens from this command. Use the Workspace or Organization token rotate commands for other scopes.",
		Example: `  # Rotate a token
  astro deployment token rotate <TOKEN_ID> --deployment <DEPLOYMENT_ID>

  # Rotate it without asking for confirmation
  astro deployment token rotate <TOKEN_ID> --deployment <DEPLOYMENT_ID> --yes`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return rotateDeploymentToken(cmd.Context(), args, out, cmd.ErrOrStderr())
		},
	}, cliout.Optional("TOKEN_ID"))
	addInertCleanOutputFlag(cmd)
	cmd.Flags().StringVarP(&name, "name", "n", "", "The name of the token to be rotated. If the name contains a space, specify the entire name within quotes \"\" ")
	cmd.Flags().BoolVarP(&forceRotate, "yes", "y", false, "Don't ask for confirmation before rotating the Deployment API token")

	addOneXWorkspaceIDNoOp(cmd.Flags())
	return cmd
}

func newDeploymentTokenDeleteCmd(out io.Writer) *cobra.Command {
	cmd := cliout.Args(&cobra.Command{
		Use:     "delete",
		Aliases: []string{"rm"},
		Short:   "Delete a Deployment API token",
		Long:    "Permanently revoke one of the Deployment's own API tokens. All access the token grants is immediately revoked. A Workspace or Organization token that has a role on the Deployment is not the Deployment's to delete: astro deployment token remove takes its role off the Deployment.",
		Example: `  # Delete a token
  astro deployment token delete <TOKEN_ID> --deployment <DEPLOYMENT_ID>

  # Delete it without asking for confirmation
  astro deployment token delete <TOKEN_ID> --deployment <DEPLOYMENT_ID> --yes`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return deleteDeploymentToken(cmd, args, out)
		},
	}, cliout.Optional("TOKEN_ID"))
	cmd.Flags().StringVarP(&name, "name", "n", "", "The name of the token to be deleted. If the name contains a space, specify the entire name within quotes \"\" ")
	cmd.Flags().BoolVarP(&forceDelete, "yes", "y", false, "Don't ask for confirmation before deleting the API token")

	addOneXWorkspaceIDNoOp(cmd.Flags())
	return cmd
}

func newDeploymentTokenRemoveCmd(out io.Writer) *cobra.Command {
	cmd := cliout.Args(&cobra.Command{
		Use:   "remove",
		Short: "Remove a Workspace or Organization API token from a Deployment",
		Long:  "Remove a Workspace or Organization API token's role on a Deployment. The token continues to work at other scopes. Which of the two it is, is worked out from the token. The Deployment's own tokens have no role to remove: astro deployment token delete deletes them. Name the token by its ID or with --name.",
		Example: `  # Remove a token's role on a Deployment
  astro deployment token remove <TOKEN_ID> --deployment <DEPLOYMENT_ID>

  # Name the token instead of giving its ID, without confirming
  astro deployment token remove --name my-token --deployment <DEPLOYMENT_ID> --yes`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return removeDeploymentToken(cmd, args, out)
		},
	}, cliout.Optional("TOKEN_ID"))
	cmd.Flags().StringVarP(&name, "name", "n", "", "The name of the Workspace or Organization API token to be removed from the Deployment. If the name contains a space, specify the entire name within quotes \"\" ")
	cmd.Flags().BoolVarP(&forceDelete, "yes", "y", false, "Don't ask for confirmation before removing the API token from the Deployment")
	return cmd
}

func newDeploymentTokenAddCmd(out io.Writer) *cobra.Command {
	cmd := cliout.Args(&cobra.Command{
		Use:   "add",
		Short: "Add a Workspace or Organization API token to a Deployment",
		Long:  "Add a Workspace or Organization API token to a Deployment with a role: DEPLOYMENT_ADMIN or a custom role name. Which of the two it is, is worked out from the token. Name the token by its ID or with --name; a Workspace token named with --name is looked for in --workspace.",
		Example: `  # Give a token admin access to a Deployment
  astro deployment token add <TOKEN_ID> --deployment <DEPLOYMENT_ID> --role DEPLOYMENT_ADMIN

  # Name the token instead of giving its ID
  astro deployment token add --name my-token --deployment <DEPLOYMENT_ID> --role DEPLOYMENT_ADMIN`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return addDeploymentToken(cmd.Context(), args, out, cmd.ErrOrStderr())
		},
	}, cliout.Optional("TOKEN_ID"))
	cmd.Flags().StringVarP(&name, "name", "n", "", "The name of the Workspace or Organization API token you want to add to a Deployment. If the name contains a space, specify the entire name within quotes \"\" ")
	cmd.Flags().StringVar(&tokenRole, "role", "", "The Deployment role to grant to the "+
		"API token: DEPLOYMENT_ADMIN or a custom role name")
	addWorkspaceFlag(cmd.Flags(), &workspaceID, "w", "Workspace a Workspace token given by name is in (default: the project's workspace inside a project with a pyproject.toml, else the current one)")
	return cmd
}

func addDeploymentToken(ctx context.Context, args []string, out, errOut io.Writer) error {
	if deploymentID == "" {
		return errRequiredFlag("deployment", "astro deployment list")
	}
	return runDeploymentTokenAdd(ctx, args, out, errOut)
}

func removeDeploymentToken(cmd *cobra.Command, args []string, out io.Writer) error {
	if deploymentID == "" {
		return errRequiredFlag("deployment", "astro deployment list")
	}
	// if an id was provided in the args we use it
	if len(args) > 0 {
		// make sure the id is lowercase
		tokenID = strings.ToLower(args[0])
	}
	return runDeploymentTokenRemoveRole(cmd, deploymentTokenOutput, out, cmd.ErrOrStderr())
}

func newOrgTokenManageCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "organization-token",
		Short: "Manage organization tokens in a Deployment",
		Long:  "Manage organization tokens in a Deployment",
	}
	cmd.SetOut(out)
	cmd.AddCommand(
		newAddOrganizationTokenDeploymentRole(out),
		newUpdateOrganizationTokenDeploymentRole(out),
		newRemoveOrganizationTokenDeploymentRole(out),
		newListOrganizationTokensInDeployment(out),
	)
	addOneXWorkspaceIDNoOp(cmd.PersistentFlags())
	return cmd
}

func newWorkspaceTokenManageCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "workspace-token",
		Short: "Manage workspace tokens in a Deployment",
		Long:  "Manage workspace tokens in a Deployment",
	}
	cmd.SetOut(out)
	cmd.AddCommand(
		newAddWorkspaceTokenDeploymentRole(out),
		newUpdateWorkspaceTokenDeploymentRole(out),
		newRemoveWorkspaceTokenDeploymentRole(out),
		newListWorkspaceTokensInDeployment(out),
	)
	return cmd
}

func newAddOrganizationTokenDeploymentRole(out io.Writer) *cobra.Command {
	cmd := cliout.Args(&cobra.Command{
		Use:   "add",
		Short: "Add an Organization API token to a Deployment",
		Long:  "Add an Organization API token to a Deployment with a role: DEPLOYMENT_ADMIN or a custom role name. Name the token by its ID or with --name.",
		Example: `  # Give an Organization token admin access to a Deployment
  astro deployment token organization-token add <ORG_TOKEN_ID> --deployment <DEPLOYMENT_ID> \
    --role DEPLOYMENT_ADMIN

  # Name the token instead of giving its ID
  astro deployment token organization-token add --name my-org-token \
    --deployment <DEPLOYMENT_ID> --role DEPLOYMENT_ADMIN`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return addOrgTokenToDeploymentRole(cmd.Context(), args, out, cmd.ErrOrStderr())
		},
	}, cliout.Optional("ORG_TOKEN_ID"))
	addTokenNameFlag(cmd, "The name of the Organization API token you want to add to a Deployment. If the name contains a space, specify the entire name within quotes \"\" ", "org-token-name")
	cmd.Flags().StringVar(&tokenRole, "role", "", "The Deployment role to add to the "+
		"Organization API token: DEPLOYMENT_ADMIN or a custom role name")
	return cmd
}

func newUpdateOrganizationTokenDeploymentRole(out io.Writer) *cobra.Command {
	cmd := cliout.Args(&cobra.Command{
		Use:   "update",
		Short: "Update an Organization API token's Deployment Role",
		Long:  "Update an Organization API token's Deployment Role to DEPLOYMENT_ADMIN or a custom role name. Name the token by its ID or with --name.",
		Example: `  # Change an Organization token's role in a Deployment
  astro deployment token organization-token update <ORG_TOKEN_ID> --deployment <DEPLOYMENT_ID> \
    --role DEPLOYMENT_ADMIN

  # Name the token instead of giving its ID
  astro deployment token organization-token update --name my-org-token \
    --deployment <DEPLOYMENT_ID> --role DEPLOYMENT_ADMIN`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return updateOrgTokenToDeploymentRole(cmd.Context(), args, out, cmd.ErrOrStderr())
		},
	}, cliout.Optional("ORG_TOKEN_ID"))
	addTokenNameFlag(cmd, "The name of the Organization API token you want to update in a Deployment. If the name contains a space, specify the entire name within quotes \"\" ", "org-token-name")
	cmd.Flags().StringVar(&tokenRole, "role", "", "The Deployment role to update the "+
		"Organization API token to: DEPLOYMENT_ADMIN or a custom role name")
	return cmd
}

func newAddWorkspaceTokenDeploymentRole(out io.Writer) *cobra.Command {
	cmd := cliout.Args(&cobra.Command{
		Use:   "add",
		Short: "Add a Workspace API token's Deployment Role",
		Long:  "Add a Workspace API token to a Deployment with a role: DEPLOYMENT_ADMIN or a custom role name. Name the token by its ID or with --name.",
		Example: `  # Give a Workspace token admin access to a Deployment
  astro deployment token workspace-token add <WORKSPACE_TOKEN_ID> --deployment <DEPLOYMENT_ID> \
    --role DEPLOYMENT_ADMIN

  # Name the token instead of giving its ID
  astro deployment token workspace-token add --name my-ws-token \
    --deployment <DEPLOYMENT_ID> --role DEPLOYMENT_ADMIN`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return addWorkspaceTokenDeploymentRole(cmd.Context(), args, out, cmd.ErrOrStderr())
		},
	}, cliout.Optional("WORKSPACE_TOKEN_ID"))
	addTokenNameFlag(cmd, "The name of the WORKSPACE API token you want to add to a Deployment. If the name contains a space, specify the entire name within quotes \"\" ", "workspace-token-name")
	cmd.Flags().StringVar(&tokenRole, "role", "", "The Deployment role to grant to the "+
		"Workspace API token: DEPLOYMENT_ADMIN or a custom role name")
	addWorkspaceFlag(cmd.Flags(), &workspaceID, "w", "Workspace the token is in (default: the project's workspace inside a project with a pyproject.toml, else the current one)", oneXWorkspaceID)
	return cmd
}

func newUpdateWorkspaceTokenDeploymentRole(out io.Writer) *cobra.Command {
	cmd := cliout.Args(&cobra.Command{
		Use:   "update",
		Short: "Update a Workspace API token's Deployment Role",
		Long:  "Update a Workspace API token's Deployment Role to DEPLOYMENT_ADMIN or a custom role name. Name the token by its ID or with --name.",
		Example: `  # Change a Workspace token's role in a Deployment
  astro deployment token workspace-token update <WORKSPACE_TOKEN_ID> --deployment <DEPLOYMENT_ID> \
    --role DEPLOYMENT_ADMIN

  # Name the token instead of giving its ID
  astro deployment token workspace-token update --name my-ws-token \
    --deployment <DEPLOYMENT_ID> --role DEPLOYMENT_ADMIN`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return updateWorkspaceTokenDeploymentRole(cmd.Context(), args, out, cmd.ErrOrStderr())
		},
	}, cliout.Optional("WORKSPACE_TOKEN_ID"))
	addTokenNameFlag(cmd, "The name of the WORKSPACE API token you want to update in a Deployment. If the name contains a space, specify the entire name within quotes \"\" ", "workspace-token-name")
	cmd.Flags().StringVar(&tokenRole, "role", "", "The Deployment role to grant to the "+
		"Workspace API token: DEPLOYMENT_ADMIN or a custom role name")
	addOneXWorkspaceIDNoOp(cmd.Flags())
	return cmd
}

func addOrgTokenToDeploymentRole(ctx context.Context, args []string, out, errOut io.Writer) error {
	return setTokenDeploymentRole(ctx, args, out, errOut, tokenKindOrganization, tokenRoleAdd)
}

func updateOrgTokenToDeploymentRole(ctx context.Context, args []string, out, errOut io.Writer) error {
	return setTokenDeploymentRole(ctx, args, out, errOut, tokenKindOrganization, tokenRoleUpdate)
}

func addWorkspaceTokenDeploymentRole(ctx context.Context, args []string, out, errOut io.Writer) error {
	return setTokenDeploymentRole(ctx, args, out, errOut, tokenKindWorkspace, tokenRoleAdd)
}

func updateWorkspaceTokenDeploymentRole(ctx context.Context, args []string, out, errOut io.Writer) error {
	return setTokenDeploymentRole(ctx, args, out, errOut, tokenKindWorkspace, tokenRoleUpdate)
}

func newRemoveOrganizationTokenDeploymentRole(out io.Writer) *cobra.Command {
	cmd := cliout.Args(&cobra.Command{
		Use:     "remove",
		Aliases: []string{"rm"},
		Short:   "Remove an Organization API token's Deployment Role",
		Long:    "Remove an Organization API token's Deployment Role. Name the token by its ID or with --name.",
		Example: `  # Remove an Organization token's role in a Deployment
  astro deployment token organization-token remove <ORG_TOKEN_ID> --deployment <DEPLOYMENT_ID>

  # Name the token instead of giving its ID
  astro deployment token organization-token remove --name my-org-token \
    --deployment <DEPLOYMENT_ID>`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return removeOrgTokenFromDeploymentRole(cmd, args, out)
		},
	}, cliout.Optional("ORG_TOKEN_ID"))
	addTokenNameFlag(cmd, "The name of the Organization API token you want to remove from a Deployment. If the name contains a space, specify the entire name within quotes \"\" ", "org-token-name")
	return cmd
}

func newRemoveWorkspaceTokenDeploymentRole(out io.Writer) *cobra.Command {
	cmd := cliout.Args(&cobra.Command{
		Use:     "remove",
		Aliases: []string{"rm"},
		Short:   "Remove a Workspace API token's Deployment Role",
		Long:    "Remove a Workspace API token's Deployment Role. Name the token by its ID or with --name.",
		Example: `  # Remove a Workspace token's role in a Deployment
  astro deployment token workspace-token remove <WORKSPACE_TOKEN_ID> --deployment <DEPLOYMENT_ID>

  # Name the token instead of giving its ID
  astro deployment token workspace-token remove --name my-ws-token \
    --deployment <DEPLOYMENT_ID>`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return removeWorkspaceTokenDeploymentRole(cmd, args, out)
		},
	}, cliout.Optional("WORKSPACE_TOKEN_ID"))
	addTokenNameFlag(cmd, "The name of the WORKSPACE API token you want to remove from a Deployment. If the name contains a space, specify the entire name within quotes \"\" ", "workspace-token-name")
	addWorkspaceFlag(cmd.Flags(), &workspaceID, "w", "Workspace the token is in (default: the project's workspace inside a project with a pyproject.toml, else the current one)", oneXWorkspaceID)
	return cmd
}

func removeOrgTokenFromDeploymentRole(cmd *cobra.Command, args []string, out io.Writer) error {
	if deploymentID == "" {
		return errRequiredFlag("deployment", "astro deployment list")
	}
	// if an id was provided in the args we use it
	if len(args) > 0 {
		// make sure the id is lowercase
		orgTokenID = strings.ToLower(args[0])
	}

	return runDeploymentTokenRemove(cmd, deploymentTokenOutput, out, cmd.ErrOrStderr(), tokenKindOrganization)
}

func removeWorkspaceTokenDeploymentRole(cmd *cobra.Command, args []string, out io.Writer) error {
	if deploymentID == "" {
		return errRequiredFlag("deployment", "astro deployment list")
	}
	// if an id was provided in the args we use it
	if len(args) > 0 {
		// make sure the id is lowercase
		workspaceTokenID = strings.ToLower(args[0])
	}

	return runDeploymentTokenRemove(cmd, deploymentTokenOutput, out, cmd.ErrOrStderr(), tokenKindWorkspace)
}

func newListOrganizationTokensInDeployment(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List all Organization API tokens in a Deployment",
		Long:  "List all Organization API tokens in a Deployment",
		Example: `  # List the Organization tokens with a role in a Deployment
  astro deployment token organization-token list --deployment <DEPLOYMENT_ID>`,
	}
	addListLimit(cmd, "Organization API tokens", "The scope filter runs locally, so every page is read before the limit applies", func(cmd *cobra.Command, limit int) error {
		return listOrganizationTokensInDeployment(cmd.Context(), out, cmd.ErrOrStderr(), limit)
	})
	return cmd
}

func newListWorkspaceTokensInDeployment(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List all Workspace API tokens in a Deployment",
		Long:  "List all Workspace API tokens in a Deployment",
		Example: `  # List the Workspace tokens with a role in a Deployment
  astro deployment token workspace-token list --deployment <DEPLOYMENT_ID>`,
	}
	addOneXWorkspaceIDNoOp(cmd.Flags())
	addListLimit(cmd, "Workspace API tokens", "The scope filter runs locally, so every page is read before the limit applies", func(cmd *cobra.Command, limit int) error {
		return listWorkspaceTokensInDeployment(cmd.Context(), out, cmd.ErrOrStderr(), limit)
	})
	return cmd
}

func listOrganizationTokensInDeployment(ctx context.Context, out, errOut io.Writer, limit int) error {
	if deploymentID == "" {
		return errRequiredFlag("deployment", "astro deployment list")
	}
	// if an id was provided in the args we use it

	return runDeploymentTokenList(ctx, limit, deploymentTokenOutput, out, errOut, deployment.DeploymentTokenTypeORGANIZATION)
}

func listWorkspaceTokensInDeployment(ctx context.Context, out, errOut io.Writer, limit int) error {
	if deploymentID == "" {
		return errRequiredFlag("deployment", "astro deployment list")
	}
	// if an id was provided in the args we use it

	return runDeploymentTokenList(ctx, limit, deploymentTokenOutput, out, errOut, deployment.DeploymentTokenTypeWORKSPACE)
}

func listDeploymentToken(ctx context.Context, out, errOut io.Writer, limit int) error {
	if deploymentID == "" {
		return errRequiredFlag("deployment", "astro deployment list")
	}
	return runDeploymentTokenList(ctx, limit, deploymentTokenOutput, out, errOut)
}

func createDeploymentToken(out, errOut io.Writer) error {
	if deploymentID == "" {
		return errRequiredFlag("deployment", "astro deployment list")
	}
	if tokenName == "" {
		// no role was provided so ask the user for it
		answer, err := input.Text("Enter a name for the new Deployment API token: ", input.AnsweredBy("--name"))
		if err != nil {
			return err
		}
		tokenName = answer
	}

	if tokenRole == "" {
		// no role was provided so ask the user for it
		answer, err := input.Text("Enter a role for the new Deployment API token (Possible values are DEPLOYMENT_ADMIN or a custom role name): ", input.AnsweredBy("--role"))
		if err != nil {
			return err
		}
		tokenRole = answer
	}

	return runDeploymentTokenCreate(deploymentTokenOutput, out, errOut)
}

func updateDeploymentToken(ctx context.Context, args []string, out, errOut io.Writer) error {
	if deploymentID == "" {
		return errRequiredFlag("deployment", "astro deployment list")
	}
	// if an id was provided in the args we use it
	if len(args) > 0 {
		// make sure the id is lowercase
		tokenID = strings.ToLower(args[0])
	}

	return runDeploymentTokenUpdate(ctx, deploymentTokenOutput, out, errOut)
}

func rotateDeploymentToken(ctx context.Context, args []string, out, errOut io.Writer) error {
	if deploymentID == "" {
		return errRequiredFlag("deployment", "astro deployment list")
	}
	// if an id was provided in the args we use it
	if len(args) > 0 {
		// make sure the id is lowercase
		tokenID = strings.ToLower(args[0])
	}
	return runDeploymentTokenRotate(ctx, deploymentTokenOutput, out, errOut)
}

func deleteDeploymentToken(cmd *cobra.Command, args []string, out io.Writer) error {
	if deploymentID == "" {
		return errRequiredFlag("deployment", "astro deployment list")
	}
	// if an id was provided in the args we use it
	if len(args) > 0 {
		// make sure the id is lowercase
		tokenID = strings.ToLower(args[0])
	}

	return runDeploymentTokenDelete(cmd, deploymentTokenOutput, out, cmd.ErrOrStderr())
}

func getOverrideUntil(until, forDuration string) (*time.Time, error) {
	if until != "" {
		untilParsed, err := time.Parse(time.RFC3339, until)
		if err != nil {
			return nil, err
		}
		return &untilParsed, nil
	}
	if forDuration != "" {
		forDurationParsed, err := time.ParseDuration(forDuration)
		if err != nil {
			return nil, err
		}
		overrideUntil := time.Now().Add(forDurationParsed)
		return &overrideUntil, nil
	}
	return nil, nil
}

func fromCsv(s string) *[]string {
	ss := strings.Split(strings.TrimSpace(s), ",")
	return &ss
}
