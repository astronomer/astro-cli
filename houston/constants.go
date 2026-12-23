package houston

// Houston Constants
const (
	// RBAC
	SystemAdminRole      = "SYSTEM_ADMIN"
	SystemEditorRole     = "SYSTEM_EDITOR"
	SystemViewerRole     = "SYSTEM_VIEWER"
	WorkspaceAdminRole   = "WORKSPACE_ADMIN"
	WorkspaceViewerRole  = "WORKSPACE_VIEWER"
	WorkspaceEditorRole  = "WORKSPACE_EDITOR"
	DeploymentRole       = "DEPLOYMENT"
	DeploymentAdminRole  = "DEPLOYMENT_ADMIN"
	DeploymentEditorRole = "DEPLOYMENT_EDITOR"
	DeploymentViewerRole = "DEPLOYMENT_VIEWER"
	NoneRole             = "NONE"

	// Deployment
	AirflowURLType   = "airflow"
	DagServerURLType = "dagserver"
	RegistryURLType  = "registry"

	CeleryExecutorType     = "CeleryExecutor"
	LocalExecutorType      = "LocalExecutor"
	KubernetesExecutorType = "KubernetesExecutor"
	AstroExecutorType      = "AstroExecutor"

	GitSyncDeploymentType = "git_sync"
	VolumeDeploymentType  = "volume"
	ImageDeploymentType   = "image"
	DagOnlyDeploymentType = "dag_deploy"

	// Available on Houston >= 2.1.0.
	HelmDeploymentMode     = "helm"
	OperatorDeploymentMode = "operator"

	// AdoptionFieldsVersion is the first Houston release the CLI selects isAdopted and
	// adoptionRegistryManagedByApc on; an older schema may lack them, which fails the whole query.
	AdoptionFieldsVersion = "2.2.0"

	DagDeployDocsLink    = "https://www.astronomer.io/docs/software/deploy-dags/"
	DeployViaCLIDocsLink = "https://www.astronomer.io/docs/software/deploy-cli/"
)
