package apc

import (
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/astronomer/astro-cli/apc/deployment"
	"github.com/astronomer/astro-cli/houston"
	"github.com/astronomer/astro-cli/pkg/input"
)

const (
	celeryExecutorArg     = "celery"
	localExecutorArg      = "local"
	kubernetesExecutorArg = "kubernetes"
	k8sExecutorArg        = "k8s"
	astroExecutorArg      = "astro"

	cliDeploymentHardDeletePrompt              = "\nWarning: This action permanently deletes all data associated with this Deployment, including the database. You will not be able to recover it. Proceed with delete?"
	cliDeploymentUnadoptPrompt                 = "\nWarning: This permanently removes the Deployment record from APC. The Airflow custom resource, its namespace, and its metadata database are left untouched, but this action cannot be undone from the CLI. Proceed with unadopt?"
	deploymentTypeCmdMessage                   = "Dag Deployment mechanism: image, volume, git_sync, dag_deploy"
	continueSubMsg                             = " for more details. Do you want to continue?"
	CreateDeploymentWithTypeDagDeployPromptMsg = "\nthis is an experimental feature. Please use with caution. See the APC documentation at " + houston.DagDeployDocsLink + continueSubMsg
	UpdateDeploymentTypeToDagDeployPromptMsg   = "\nthis is an experimental feature. Please use with caution. Changing to a Dag-only Deployment will erase all of the currently deployed Dags in this deployment. To keep running your Dags, you must redeploy them to the deployment. See the APC documentation at " + houston.DagDeployDocsLink + continueSubMsg
	UpdateDeploymentTypeFromDagDeployPromptMsg = "\nchanging from a Dag-only deployment will erase all of the currently deployed Dags in this deployment. To keep running your Dags, you must redeploy them to the deployment. See the APC documentation at " + houston.DeployViaCLIDocsLink + continueSubMsg
	SkipUserPromptMsgForCreateDeployment       = "Skip user confirmation prompt for creating a deployment with type: dag_deploy (experimental feature)"
	SkipUserPromptMsgForUpdateDeployment       = "Skip user confirmation prompt for updating the deployment type to/from dag_deploy (experimental feature)"
)

var (
	skipPrompt                  bool
	allDeployments              bool
	cancel                      bool
	hardDelete                  bool
	executor                    string
	airflowVersion              string
	deploymentCreateLabel       string
	deploymentUpdateLabel       string
	deploymentUpdateDescription string
	// have to use two different executor flags for create and update commands otherwise both commands override this value
	executorUpdate          string
	deploymentID            string
	desiredAirflowVersion   string
	cloudRole               string
	releaseName             string
	nfsLocation             string
	dagDeploymentType       string
	createTriggererReplicas int
	updateTriggererReplicas int
	gitRevision             string
	gitRepoURL              string
	gitBranchName           string
	gitDAGDir               string
	gitSyncInterval         int
	sshKey                  string
	knowHosts               string
	runtimeVersion          string
	desiredRuntimeVersion   string
	clusterID               string
	deploymentMode          string

	// errNoAppConfig is a create with no platform settings to read: the
	// lookup when the tree was built failed, and none was asked for since.
	errNoAppConfig = errors.New("could not read this platform's settings for a new Deployment; check your login and try again")

	hibernateUntil       string
	hibernateForDuration string
	hibernateRemove      bool
	hibernateForce       bool

	adoptName                    string
	adoptNamespace               string
	adoptLabel                   string
	adoptDescription             string
	adoptUseApcLogging           bool
	adoptUseApcRegistry          bool
	adoptAcceptIncompatibilities bool

	deploymentAdoptExample = `
$ astro deployment adopt --cluster-id=<cluster-id> --name=<cr-name> --namespace=<cr-namespace> --workspace-id=<workspace-id>
`
	deploymentUnadoptExample = `
$ astro deployment unadopt --deployment-id=<deployment-id>
`
	deploymentCreateExample = `
# Create new deployment with Celery executor (default: celery without params).
$ astro deployment create --label=new-deployment-name --executor=celery

# Create new deployment with Local executor.
$ astro deployment create --label=new-deployment-name-local --executor=local

# Create new deployment with Kubernetes executor.
$ astro deployment create --label=new-deployment-name-k8s --executor=k8s --airflow-version=2.4.1

# Create new deployment with Astronomer Runtime.
$ astro deployment create --label=my-new-deployment --executor=k8s --runtime-version=6.0.1
`
	deploymentCreateExampleAPCV1 = `
# Create new deployment with Celery executor (default: celery without params).
$ astro deployment create --label=new-deployment-name --executor=celery --cluster-id=123

# Create new deployment with Local executor.
$ astro deployment create --label=new-deployment-name-local --executor=local --cluster-id=123

# Create new deployment with Kubernetes executor.
$ astro deployment create --label=new-deployment-name-k8s --executor=k8s --airflow-version=2.4.1 --cluster-id=123

# Create new deployment with Astronomer Runtime.
$ astro deployment create --label=my-new-deployment --executor=k8s --runtime-version=6.0.1 --cluster-id=123

# Create Operator deployment (APC 2.1.0+).
$ astro deployment create --label=my-operator-deployment --executor=k8s --cluster-id=123 --mode=operator

# Create Operator deployment with Astro executor (APC 2.3.0+, Airflow 3 Runtime).
$ astro deployment create --label=my-astro-deployment --executor=astro --runtime-version=3.1-1 --cluster-id=123 --mode=operator
`

	createExampleDagDeployment = `
# Create new deployment with Kubernetes executor and dag deployment type volume and nfs location.
$ astro deployment create --label=my-new-deployment --executor=k8s --airflow-version=2.4.1 --dag-deployment-type=volume --nfs-location=test:/test
`
	createExampleDagDeploymentAPCV1 = `
# Create new deployment with Kubernetes executor and dag deployment type volume and nfs location.
$ astro deployment create --label=my-new-deployment --executor=k8s --airflow-version=2.4.1 --dag-deployment-type=volume --nfs-location=test:/test --cluster-id=123
`

	deploymentAirflowUpgradeExample = `
  $ astro deployment airflow upgrade --deployment-id=<deployment-id> --desired-airflow-version=<desired-airflow-version>

# Abort the initial airflow upgrade step:
  $ astro deployment airflow upgrade --cancel --deployment-id=<deployment-id>
`
	deploymentRuntimeUpgradeExample = `
$ astro deployment runtime upgrade --deployment-id=<deployment-id> --desired-runtime-version=<desired-runtime-version>
# Abort the initial runtime upgrade step:
$ astro deployment runtime upgrade --deployment-id=<deployment-id> --cancel
`
	deploymentRuntimeMigrateExample = `
$ astro deployment runtime migrate --deployment-id=<deployment-id>
# Abort the initial runtime migrate step:
$ astro deployment runtime migrate --deployment-id=<deployment-id> --cancel
`
)

func newDeploymentRootCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "deployment",
		Aliases: []string{"de", "deployments"},
		Short:   "Manage APC Deployments",
		Long:    "Deployments are individual Airflow clusters running on an installation of the APC platform.",
	}
	cmd.PersistentFlags().StringVar(&workspaceID, "workspace-id", "", "ID of the workspace in which you want to manage deployments, you can leave it empty if you want to use your current context's workspace ID")
	cmd.AddCommand(
		newDeploymentCreateCmd(out),
		newDeploymentListCmd(out),
		newDeploymentUpdateCmd(out),
		newDeploymentDeleteCmd(out),
		newDeploymentHibernateCmd(out),
		newDeploymentWakeUpCmd(out),
		newDeploymentAdoptCmd(out),
		newDeploymentUnadoptCmd(out),
		newLogsCmd(out),
		newDeploymentSaRootCmd(out),
		newDeploymentUserRootCmd(out),
		newDeploymentAirflowRootCmd(out),
		newDeploymentTeamRootCmd(out),
	)

	if appConfig != nil && appConfig.Flags.AstroRuntimeEnabled {
		cmd.AddCommand(newDeploymentRuntimeRootCmd(out))
	}

	return cmd
}

func newDeploymentCreateCmd(out io.Writer) *cobra.Command {
	// Try to get Houston version, but use global variable if client is not available
	localHoustonVersion := houstonVersion
	if houstonClient != nil {
		if version, err := houstonClient.GetPlatformVersion(nil); err == nil {
			localHoustonVersion = version
		}
	}

	example := deploymentCreateExample
	if houston.VerifyVersionMatch(localHoustonVersion, houston.VersionRestrictions{GTE: "1.0.0"}) {
		example = deploymentCreateExampleAPCV1
	}
	cmd := &cobra.Command{
		Use:     "create",
		Aliases: []string{"cr"},
		Short:   "Create a new APC Deployment",
		Long:    "Create a new APC Deployment",
		Example: example,
		RunE: func(cmd *cobra.Command, args []string) error {
			return deploymentCreate(cmd, out)
		},
	}

	cmd.Flags().BoolVarP(&skipPrompt, "force", "f", false, SkipUserPromptMsgForCreateDeployment)

	var nfsMountDAGDeploymentEnabled, triggererEnabled, gitSyncDAGDeploymentEnabled, runtimeEnabled, dagOnlyDeployEnabled bool
	if appConfig != nil {
		nfsMountDAGDeploymentEnabled = appConfig.Flags.NfsMountDagDeployment
		triggererEnabled = appConfig.Flags.TriggererEnabled
		gitSyncDAGDeploymentEnabled = appConfig.Flags.GitSyncEnabled
		runtimeEnabled = appConfig.Flags.AstroRuntimeEnabled
		dagOnlyDeployEnabled = appConfig.Flags.DagOnlyDeployment
	}

	// let's hide under feature flag
	if nfsMountDAGDeploymentEnabled || gitSyncDAGDeploymentEnabled || dagOnlyDeployEnabled {
		cmd.Flags().StringVarP(&dagDeploymentType, "dag-deployment-type", "t", "", deploymentTypeCmdMessage)
	}

	if nfsMountDAGDeploymentEnabled {
		if houston.VerifyVersionMatch(localHoustonVersion, houston.VersionRestrictions{GTE: "1.0.0"}) {
			cmd.Example += createExampleDagDeploymentAPCV1
		} else {
			cmd.Example += createExampleDagDeployment
		}
		cmd.Flags().StringVarP(&nfsLocation, "nfs-location", "n", "", "NFS Volume Mount, specified as: <IP>:/<path>. Input is automatically prepended with 'nfs://' - do not include.")
	}

	if gitSyncDAGDeploymentEnabled {
		addGitSyncDeploymentFlags(cmd)
	}

	if triggererEnabled {
		cmd.Flags().IntVarP(&createTriggererReplicas, "triggerer-replicas", "", 0, "Number of replicas to use for triggerer airflow component, valid 0-2")
	}

	if runtimeEnabled {
		cmd.Flags().StringVarP(&runtimeVersion, "runtime-version", "", "", "Add desired Astronomer Runtime version: e.g: 4.2.2 or 5.0.0")
	}

	cmd.Flags().StringVarP(&deploymentCreateLabel, "label", "l", "", "Label of your deployment")
	cmd.Flags().StringVarP(&executor, "executor", "e", celeryExecutorArg, "The executor used in your Airflow deployment, one of: local, celery, kubernetes, or astro")
	cmd.Flags().StringVarP(&airflowVersion, "airflow-version", "a", "", "Add desired Airflow version parameter: e.g: 1.10.5 or 1.10.7")
	cmd.Flags().StringVarP(&releaseName, "release-name", "r", "", "Set custom release-name if possible")
	cmd.Flags().StringVarP(&cloudRole, "cloud-role", "c", "", "Set cloud role to annotate service accounts in deployment")

	if houston.VerifyVersionMatch(localHoustonVersion, houston.VersionRestrictions{GTE: "1.0.0"}) {
		cmd.Flags().StringVarP(&clusterID, "cluster-id", "", "", "Set cluster ID to create deployment in ")
		_ = cmd.MarkFlagRequired("cluster-id")
	}

	if houston.VerifyVersionMatch(localHoustonVersion, houston.VersionRestrictions{GTE: "2.1.0"}) {
		cmd.Flags().StringVarP(&deploymentMode, "mode", "", "", "Deployment mode, one of: helm (default), operator")
	}
	_ = cmd.MarkFlagRequired("label")
	return cmd
}

func newDeploymentDeleteCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "delete [deployment ID]",
		Aliases: []string{"de"},
		Short:   "Delete an Airflow Deployment",
		Long:    "Delete an Airflow Deployment",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return deploymentDelete(cmd, args, out)
		},
	}
	// Deprecated (PLX-575): deletions are always hard deletes now, so --hard is a
	// no-op. It is kept (hidden + deprecation notice) so existing scripts that
	// pass --hard keep working; remove it in a future major release.
	cmd.Flags().BoolVar(&hardDelete, "hard", false, "Deprecated: deletions always remove all infrastructure and records for the Deployment")
	_ = cmd.Flags().MarkDeprecated("hard", "deletions are always hard deletes; the --hard flag no longer has any effect")
	return cmd
}

//nolint:dupl
func newDeploymentHibernateCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "hibernate [deployment ID]",
		Aliases: []string{"hb"},
		Short:   "Hibernate a Deployment",
		Long:    "Hibernate a Deployment. Overrides any existing hibernation schedule and sets the Deployment to hibernate for a specific duration or until a specific time. Use the '--remove-override' flag to remove any existing override and resume the regular hibernation schedule.",
		Example: `
# Hibernate until the override is removed.
$ astro deployment hibernate <deployment-id>

# Hibernate for a duration.
$ astro deployment hibernate <deployment-id> --for 2h30m

# Hibernate until a specific time.
$ astro deployment hibernate <deployment-id> --until 2024-06-01T12:00:00Z

# Remove any existing override and resume the regular hibernation schedule.
$ astro deployment hibernate <deployment-id> --remove-override
`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return deploymentHibernate(cmd, args, true, out)
		},
	}
	addHibernationFlags(cmd, "hibernate")
	return cmd
}

//nolint:dupl
func newDeploymentWakeUpCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "wake-up [deployment ID]",
		Aliases: []string{"wu"},
		Short:   "Wake up a Deployment",
		Long:    "Wake up a Deployment from hibernation. Overrides any existing hibernation schedule and sets the Deployment to run for a specific duration or until a specific time. Use the '--remove-override' flag to remove any existing override and resume the regular hibernation schedule.",
		Example: `
# Wake up until the override is removed.
$ astro deployment wake-up <deployment-id>

# Wake up for a duration.
$ astro deployment wake-up <deployment-id> --for 4h

# Wake up until a specific time.
$ astro deployment wake-up <deployment-id> --until 2024-06-01T18:00:00Z

# Remove any existing override and resume the regular hibernation schedule.
$ astro deployment wake-up <deployment-id> --remove-override
`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return deploymentHibernate(cmd, args, false, out)
		},
	}
	addHibernationFlags(cmd, "wake up")
	return cmd
}

func addHibernationFlags(cmd *cobra.Command, action string) {
	cmd.Flags().StringVarP(&hibernateUntil, "until", "u", "", "Set the override period using an end date and time. Example value: 2021-01-01T00:00:00Z")
	cmd.Flags().StringVarP(&hibernateForDuration, "for", "d", "", "Set the override period using a duration. Example value: 1h30m")
	cmd.Flags().BoolVarP(&hibernateRemove, "remove-override", "r", false, "Remove any existing override and resume the regular hibernation schedule.")
	cmd.Flags().BoolVarP(&hibernateForce, "force", "f", false, fmt.Sprintf("Force %s. The CLI will not prompt to confirm before updating the Deployment.", action))
	cmd.MarkFlagsMutuallyExclusive("until", "for", "remove-override")
}

func newDeploymentAdoptCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "adopt",
		Short:   "Adopt an existing operator-managed Airflow custom resource into APC",
		Long:    "Adopt an existing operator-managed Airflow custom resource into APC. The custom resource, its namespace, and its metadata database are left untouched; adopting only creates the corresponding Deployment record in APC.",
		Example: deploymentAdoptExample,
		RunE: func(cmd *cobra.Command, args []string) error {
			return deploymentAdopt(cmd, out)
		},
	}
	cmd.Flags().StringVarP(&clusterID, "cluster-id", "", "", "ID of the cluster the Airflow custom resource is running on")
	cmd.Flags().StringVarP(&adoptName, "name", "", "", "metadata.name of the existing Airflow custom resource (CR)")
	cmd.Flags().StringVarP(&adoptNamespace, "namespace", "", "", "Kubernetes namespace of the existing Airflow custom resource (CR)")
	cmd.Flags().StringVarP(&adoptLabel, "label", "l", "", "Label for the adopted Deployment; if omitted, APC defaults it to the --name value")
	cmd.Flags().StringVarP(&adoptDescription, "description", "", "", "Description for the adopted Deployment")
	cmd.Flags().BoolVarP(&adoptUseApcLogging, "use-apc-logging", "", false, "Route the adopted Deployment's logs through APC logging")
	cmd.Flags().BoolVarP(&adoptUseApcRegistry, "use-apc-registry", "", false, "Use the APC in-cluster registry for the adopted Deployment, so 'astro deploy' can push its images. If unset, a Deployment that pulls from its own registry keeps doing so and is updated with 'astro deploy --remote'")
	cmd.Flags().BoolVarP(&adoptAcceptIncompatibilities, "accept-incompatibilities", "", true, "Adopt even if the custom resource has fields with no APC representation")
	_ = cmd.MarkFlagRequired("cluster-id")
	_ = cmd.MarkFlagRequired("name")
	_ = cmd.MarkFlagRequired("namespace")
	return cmd
}

func newDeploymentUnadoptCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "unadopt",
		Short:   "Release an adopted Deployment back to operator-only management",
		Long:    "Release an adopted Deployment back to operator-only management. The Airflow custom resource, its namespace, and its metadata database are left untouched; only the APC Deployment record is removed.",
		Example: deploymentUnadoptExample,
		RunE: func(cmd *cobra.Command, args []string) error {
			return deploymentUnadopt(cmd, out)
		},
	}
	cmd.Flags().StringVarP(&deploymentID, "deployment-id", "d", "", "ID of the adopted Deployment to release")
	_ = cmd.MarkFlagRequired("deployment-id")
	return cmd
}

func newDeploymentListCmd(out io.Writer) *cobra.Command {
	// Try to get Houston version, but use global variable if client is not available
	localHoustonVersion := houstonVersion
	if houstonClient != nil {
		if version, err := houstonClient.GetPlatformVersion(nil); err == nil {
			localHoustonVersion = version
		}
	}
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List Airflow Deployment",
		Long:    "List Airflow Deployment",
		RunE: func(cmd *cobra.Command, args []string) error {
			return deploymentList(cmd, out)
		},
	}
	cmd.Flags().BoolVarP(&allDeployments, "all", "a", false, "Show Deployments across all Workspaces")
	if houston.VerifyVersionMatch(localHoustonVersion, houston.VersionRestrictions{GTE: "1.0.0"}) {
		cmd.Flags().StringVarP(&clusterID, "cluster-id", "", "", "Show Deployments from the specified cluster")
	}
	return cmd
}

func newDeploymentUpdateCmd(out io.Writer) *cobra.Command {
	example := `
# update executor for given deployment
$ astro deployment update [deployment ID] --executor=celery`
	updateExampleDagDeployment := `

# update dag deployment strategy
$ astro deployment update [deployment ID] --dag-deployment-type=volume --nfs-location=test:/test`
	cmd := &cobra.Command{
		Use:     "update",
		Aliases: []string{"up"},
		Short:   "Update Airflow Deployments",
		Long:    "Update Airflow Deployments",
		Example: example,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return deploymentUpdate(cmd, args, dagDeploymentType, nfsLocation, out)
		},
	}

	cmd.Flags().BoolVarP(&skipPrompt, "force", "f", false, SkipUserPromptMsgForUpdateDeployment)

	var nfsMountDAGDeploymentEnabled, triggererEnabled, gitSyncDAGDeploymentEnabled, dagOnlyDeployEnabled bool
	if appConfig != nil {
		nfsMountDAGDeploymentEnabled = appConfig.Flags.NfsMountDagDeployment
		triggererEnabled = appConfig.Flags.TriggererEnabled
		gitSyncDAGDeploymentEnabled = appConfig.Flags.GitSyncEnabled
		dagOnlyDeployEnabled = appConfig.Flags.DagOnlyDeployment
	}

	cmd.Flags().StringVarP(&executorUpdate, "executor", "e", "", "Add executor parameter: local, celery, kubernetes, or astro")

	// let's hide under feature flag
	if nfsMountDAGDeploymentEnabled || gitSyncDAGDeploymentEnabled || dagOnlyDeployEnabled {
		cmd.Flags().StringVarP(&dagDeploymentType, "dag-deployment-type", "t", "", deploymentTypeCmdMessage)
	}

	if nfsMountDAGDeploymentEnabled {
		cmd.Example += updateExampleDagDeployment
		cmd.Flags().StringVarP(&nfsLocation, "nfs-location", "n", "", "NFS Volume Mount, specified as: <IP>:/<path>. Input is automatically prepended with 'nfs://' - do not include.")
	}

	if triggererEnabled {
		cmd.Flags().IntVarP(&updateTriggererReplicas, "triggerer-replicas", "", -1, "Number of replicas to use for triggerer Airflow component, valid 0-2")
	}

	//noline:dupl
	if gitSyncDAGDeploymentEnabled {
		addGitSyncDeploymentFlags(cmd)
	}

	cmd.Flags().StringVarP(&deploymentUpdateDescription, "description", "d", "", "Set description to update in deployment")
	cmd.Flags().StringVarP(&deploymentUpdateLabel, "label", "l", "", "Set label to update in deployment")
	cmd.Flags().StringVarP(&cloudRole, "cloud-role", "c", "", "Set cloud role to annotate service accounts in deployment")
	return cmd
}

func addGitSyncDeploymentFlags(cmd *cobra.Command) {
	const defaultSyncInterval = 60

	cmd.Flags().StringVarP(&gitRevision, "git-revision", "v", "", "Git revision (tag or hash) to check out")
	cmd.Flags().StringVarP(&gitRepoURL, "git-repository-url", "u", "", "The repository URL of the git repo")
	cmd.Flags().StringVarP(&gitBranchName, "git-branch-name", "b", "", "The Branch name of the git repo we will be syncing from")
	cmd.Flags().StringVarP(&gitDAGDir, "dag-directory-path", "p", "", "The directory where dags are stored in repo")
	cmd.Flags().IntVarP(&gitSyncInterval, "sync-interval", "s", defaultSyncInterval, "The interval in seconds in which git-sync will be polling git for updates")
	cmd.Flags().StringVarP(&sshKey, "ssh-key", "", "", "Path to the ssh public key file to use to clone your git repo")
	cmd.Flags().StringVarP(&knowHosts, "known-hosts", "", "", "Path to the known hosts file to use to clone your git repo")
}

func newDeploymentAirflowRootCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "airflow",
		Aliases: []string{"ai"},
		Short:   "Manage airflow deployments",
		Long:    "Manage airflow deployments",
	}
	cmd.AddCommand(
		newDeploymentAirflowUpgradeCmd(out),
	)
	return cmd
}

//nolint:dupl
func newDeploymentAirflowUpgradeCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "upgrade",
		Aliases: []string{"up"},
		Short:   "Upgrade Airflow version",
		Long:    "Upgrade Airflow version",
		Example: deploymentAirflowUpgradeExample,
		RunE: func(cmd *cobra.Command, args []string) error {
			return deploymentAirflowUpgrade(cmd, out)
		},
	}
	cmd.Flags().StringVarP(&deploymentID, "deployment-id", "d", "", "ID of the deployment to upgrade")
	cmd.Flags().StringVarP(&desiredAirflowVersion, "desired-airflow-version", "v", "", "Desired Airflow version to upgrade to")
	cmd.Flags().BoolVarP(&cancel, "cancel", "c", false, "Abort the initial airflow upgrade step")
	err := cmd.MarkFlagRequired("deployment-id")
	if err != nil {
		fmt.Println("error adding deployment-id flag: ", err.Error())
	}
	return cmd
}

func newDeploymentRuntimeRootCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "runtime",
		Aliases: []string{"r"},
		Short:   "Manage runtime deployments",
		Long:    "Manage runtime deployments",
	}
	cmd.AddCommand(
		newDeploymentRuntimeUpgradeCmd(out),
		newDeploymentRuntimeMigrateCmd(out),
	)
	return cmd
}

func newDeploymentRuntimeUpgradeCmd(out io.Writer) *cobra.Command { //nolint:dupl
	cmd := &cobra.Command{
		Use:     "upgrade",
		Aliases: []string{"up"},
		Short:   "Upgrade Runtime image version",
		Long:    "Upgrade Runtime image version",
		Example: deploymentRuntimeUpgradeExample,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return deploymentRuntimeUpgrade(cmd, out)
		},
	}
	cmd.Flags().StringVarP(&deploymentID, "deployment-id", "d", "", "ID of the deployment to upgrade")
	cmd.Flags().StringVarP(&desiredRuntimeVersion, "desired-runtime-version", "v", "", "Desired Runtime version you wish to upgrade your deployment to")
	cmd.Flags().BoolVarP(&cancel, "cancel", "c", false, "Abort the initial runtime upgrade step")
	err := cmd.MarkFlagRequired("deployment-id")
	if err != nil {
		fmt.Println("error adding deployment-id flag: ", err.Error())
	}
	return cmd
}

func newDeploymentRuntimeMigrateCmd(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "migrate",
		Aliases: []string{"m"},
		Short:   "Migrate to runtime image based deployment",
		Long:    "Migrate to runtime image based deployment",
		Example: deploymentRuntimeMigrateExample,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return deploymentRuntimeMigrate(cmd, out)
		},
	}
	cmd.Flags().StringVarP(&deploymentID, "deployment-id", "d", "", "ID of the deployment to migrate")
	cmd.Flags().BoolVarP(&cancel, "cancel", "c", false, "Abort the initial runtime migrate step")
	err := cmd.MarkFlagRequired("deployment-id")
	if err != nil {
		fmt.Println("error adding deployment-id flag: ", err.Error())
	}
	return cmd
}

func deploymentCreate(cmd *cobra.Command, out io.Writer) error {
	ws, err := coalesceWorkspace()
	if err != nil {
		return fmt.Errorf("failed to find a valid workspace: %w", err)
	}

	if clusterID != "" {
		appConfig, err = houston.Call(houstonClient.GetAppConfig)(houston.GetAppConfigRequest{ClusterID: clusterID, WorkspaceUUID: ws})
		if err != nil {
			return fmt.Errorf("failed to get app config: %w", err)
		}
	}
	if appConfig == nil {
		return errNoAppConfig
	}

	// Silence Usage as we have now validated command input
	cmd.SilenceUsage = true

	executorType, err := validateExecutorArg(executor)
	if err != nil {
		return err
	}

	if err := validateDeploymentModeArg(deploymentMode); err != nil {
		return err
	}

	var nfsMountDAGDeploymentEnabled, gitSyncDAGDeploymentEnabled, dagOnlyDeployEnabled bool
	if appConfig != nil {
		nfsMountDAGDeploymentEnabled = appConfig.Flags.NfsMountDagDeployment
		gitSyncDAGDeploymentEnabled = appConfig.Flags.GitSyncEnabled
		dagOnlyDeployEnabled = appConfig.Flags.DagOnlyDeployment
	}

	if !cmd.Flags().Changed("triggerer-replicas") {
		createTriggererReplicas = -1
	}

	// If it's a dag_deploy type, validate from the user first
	if !skipPrompt && dagDeploymentType == houston.DagOnlyDeploymentType {
		y, _ := input.Confirm(CreateDeploymentWithTypeDagDeployPromptMsg)
		if !y {
			fmt.Println("canceling deployment create..")
			return nil
		}
	}

	// we should validate only in case when this feature has been enabled
	if nfsMountDAGDeploymentEnabled || gitSyncDAGDeploymentEnabled || dagOnlyDeployEnabled {
		err = validateDagDeploymentArgs(dagDeploymentType, nfsLocation, gitRepoURL, false)
		if err != nil {
			return err
		}
	}
	req := &deployment.CreateDeploymentRequest{
		Label:             deploymentCreateLabel,
		WS:                ws,
		ReleaseName:       releaseName,
		CloudRole:         cloudRole,
		Executor:          executorType,
		AirflowVersion:    airflowVersion,
		RuntimeVersion:    runtimeVersion,
		DAGDeploymentType: dagDeploymentType,
		NFSLocation:       nfsLocation,
		GitRepoURL:        gitRepoURL,
		GitRevision:       gitRevision,
		GitBranchName:     gitBranchName,
		GitDAGDir:         gitDAGDir,
		SSHKey:            sshKey,
		KnownHosts:        knowHosts,
		GitSyncInterval:   gitSyncInterval,
		TriggererReplicas: createTriggererReplicas,
		ClusterID:         clusterID,
		Mode:              deploymentMode,
	}
	return deployment.Create(req, houstonClient, out, appConfig)
}

func deploymentHibernate(cmd *cobra.Command, args []string, isHibernating bool, out io.Writer) error {
	cmd.SilenceUsage = true
	return deployment.Hibernate(args[0], isHibernating, hibernateRemove, hibernateUntil, hibernateForDuration, hibernateForce, houstonClient, out)
}

func deploymentDelete(cmd *cobra.Command, args []string, out io.Writer) error {
	// Silence Usage as we have now validated command input
	cmd.SilenceUsage = true
	// Deletions are always hard deletes now (PLX-575): all data associated with
	// the Deployment, including the database, is permanently removed. Confirm
	// before proceeding.
	i, _ := input.Confirm(cliDeploymentHardDeletePrompt)
	if !i {
		fmt.Println("Exit: This command was not executed and your Deployment was not deleted.")
		return nil
	}
	return deployment.Delete(args[0], true, houstonClient, out)
}

func deploymentAdopt(cmd *cobra.Command, out io.Writer) error {
	ws, err := coalesceWorkspace()
	if err != nil {
		return fmt.Errorf("failed to find a valid workspace: %w", err)
	}

	// Silence Usage as we have now validated command input
	cmd.SilenceUsage = true

	req := &houston.AdoptDeploymentRequest{
		WorkspaceID:             ws,
		ClusterID:               clusterID,
		CRNamespace:             adoptNamespace,
		CRName:                  adoptName,
		Label:                   adoptLabel,
		Description:             adoptDescription,
		UseApcLogging:           adoptUseApcLogging,
		UseApcRegistry:          adoptUseApcRegistry,
		AcceptIncompatibilities: adoptAcceptIncompatibilities,
	}
	return deployment.Adopt(req, houstonClient, out)
}

func deploymentUnadopt(cmd *cobra.Command, out io.Writer) error {
	// Silence Usage as we have now validated command input
	cmd.SilenceUsage = true

	i, _ := input.Confirm(cliDeploymentUnadoptPrompt)
	if !i {
		fmt.Fprintln(out, "Exit: This command was not executed and your Deployment was not unadopted.")
		return nil
	}
	return deployment.Unadopt(deploymentID, houstonClient, out)
}

func deploymentList(cmd *cobra.Command, out io.Writer) error {
	ws, err := coalesceWorkspace()
	if err != nil {
		return fmt.Errorf("failed to find a valid workspace: %w", err)
	}

	// Don't validate workspace if viewing all deployments
	if allDeployments {
		ws = ""
	}

	// Silence Usage as we have now validated command input
	cmd.SilenceUsage = true

	return deployment.List(ws, allDeployments, houstonClient, out, clusterID)
}

func deploymentUpdate(cmd *cobra.Command, args []string, dagDeploymentType, nfsLocation string, out io.Writer) error {
	argsMap := map[string]string{}
	if deploymentUpdateDescription != "" {
		argsMap["description"] = deploymentUpdateDescription
	}
	if deploymentUpdateLabel != "" {
		argsMap["label"] = deploymentUpdateLabel
	}

	// Silence Usage as we have now validated command input
	cmd.SilenceUsage = true

	var nfsMountDAGDeploymentEnabled, gitSyncDAGDeploymentEnabled, dagOnlyDeployEnabled bool
	deploymentInfo, err := houston.Call(houstonClient.GetDeployment)(args[0])
	if err != nil {
		return fmt.Errorf("failed to get deployment info: %w", err)
	}
	appConfig, err = houston.Call(houstonClient.GetAppConfig)(houston.GetAppConfigRequest{
		ClusterID:      deploymentInfo.ClusterID,
		WorkspaceUUID:  deploymentInfo.Workspace.ID,
		DeploymentUUID: args[0],
	})
	if err != nil {
		return fmt.Errorf("failed to get app config: %w", err)
	}
	if appConfig != nil {
		nfsMountDAGDeploymentEnabled = appConfig.Flags.NfsMountDagDeployment
		gitSyncDAGDeploymentEnabled = appConfig.Flags.GitSyncEnabled
		dagOnlyDeployEnabled = appConfig.Flags.DagOnlyDeployment
	}

	// new dag deployment type or current dag deployment type is dag_deploy, confirm from user
	if !skipPrompt {
		// non dag_deploy to dag_deploy
		if deploymentInfo.DagDeployment.Type != houston.DagOnlyDeploymentType && dagDeploymentType == houston.DagOnlyDeploymentType {
			y, _ := input.Confirm(UpdateDeploymentTypeToDagDeployPromptMsg)
			if !y {
				fmt.Println("canceling deployment update..")
				return nil
			}
		}

		// dag_deploy to non dag_deploy
		if deploymentInfo.DagDeployment.Type == houston.DagOnlyDeploymentType && dagDeploymentType != houston.DagOnlyDeploymentType {
			y, _ := input.Confirm(UpdateDeploymentTypeFromDagDeployPromptMsg)
			if !y {
				fmt.Println("canceling deployment update..")
				return nil
			}
		}
	}

	// we should validate only in case when this feature has been enabled
	if nfsMountDAGDeploymentEnabled || gitSyncDAGDeploymentEnabled || dagOnlyDeployEnabled {
		err = validateDagDeploymentArgs(dagDeploymentType, nfsLocation, gitRepoURL, true)
		if err != nil {
			return err
		}
	}

	var executorType string
	if executorUpdate != "" {
		executorType, err = validateExecutorArg(executorUpdate)
		if err != nil {
			return err
		}
	}

	return deployment.Update(args[0], cloudRole, argsMap, dagDeploymentType, nfsLocation, gitRepoURL, gitRevision, gitBranchName, gitDAGDir, sshKey, knowHosts, executorType, gitSyncInterval, updateTriggererReplicas, houstonClient, out, appConfig)
}

func deploymentAirflowUpgrade(cmd *cobra.Command, out io.Writer) error {
	// Silence Usage as we have now validated command input
	cmd.SilenceUsage = true
	if cancel {
		return deployment.AirflowUpgradeCancel(deploymentID, houstonClient, out)
	}
	return deployment.AirflowUpgrade(deploymentID, desiredAirflowVersion, houstonClient, out)
}

func deploymentRuntimeUpgrade(cmd *cobra.Command, out io.Writer) error {
	// Silence Usage as we have now validated command input
	cmd.SilenceUsage = true
	if cancel {
		return deployment.RuntimeUpgradeCancel(deploymentID, houstonClient, out)
	}
	return deployment.RuntimeUpgrade(deploymentID, desiredRuntimeVersion, houstonClient, out)
}

func deploymentRuntimeMigrate(cmd *cobra.Command, out io.Writer) error {
	// Silence Usage as we have now validated command input
	cmd.SilenceUsage = true
	if cancel {
		return deployment.RuntimeMigrateCancel(deploymentID, houstonClient, out)
	}
	return deployment.RuntimeMigrate(deploymentID, houstonClient, out)
}
