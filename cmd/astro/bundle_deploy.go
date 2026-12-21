package astro

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/astronomer/astro-cli/cmd/cliout"
	"github.com/astronomer/astro-cli/cmd/utils"
	"github.com/astronomer/astro-cli/config"
	"github.com/astronomer/astro-cli/internal/astrosession"
	manifestdeploy "github.com/astronomer/astro-cli/internal/deploy"
	astrov1 "github.com/astronomer/astro-cli/internal/platform/astro/clients/astrov1"
	astrodeploy "github.com/astronomer/astro-cli/internal/platform/astro/deploy"
	"github.com/astronomer/astro-cli/internal/platform/astro/deployment"
	"github.com/astronomer/astro-cli/pkg/input"
	"github.com/astronomer/astro-cli/pkg/manifest"
	"github.com/astronomer/astro-cli/pkg/util"
)

// The transport astro bundle deploy calls, vars so a test can stand in for
// the upload and the delete.
var (
	DeployBundle = astrodeploy.DeployBundle
	DeleteBundle = astrodeploy.DeleteBundle
)

// waitForBundle waits for a Deployment to take a bundle deploy or delete. A
// var so a test need not sit through the poll's sleeps.
var waitForBundle = astrodeploy.WaitForBundle

// deployBundleOptions are astro bundle deploy's flags.
type deployBundleOptions struct {
	// A Dag bundle's: the project's Dags go to the Dag bundle called name.
	name          string
	noDagsBaseDir bool

	// A non-Dag bundle's (nonDagBundleFlags).
	mountPath   string
	bundleType  string
	delete      bool
	cosmosBoost bool
	gitMetadata bool

	// Both kinds'.
	deployment  string
	workspace   string
	description string
	wait        bool
	waitTime    time.Duration
	output      cliout.Format
}

func newBundleDeployCmd() *cobra.Command {
	o := &deployBundleOptions{}
	types := strings.Join(astrodeploy.BundleTypeNames(), ", ")
	cmd := cliout.Args(&cobra.Command{
		Use:   "deploy",
		Short: "Deploy a Dag bundle (this project's Dags) or a non-Dag bundle (such as a dbt project)",
		Long: "Deploy a bundle to a Deployment on Astro. It ships one of two kinds.\n\n" +
			"A Dag bundle: with --name, this project's Dags go to the Dag bundle of that name, instead of the Deployment's default one. " +
			"Run it from the root of a project with a pyproject.toml. Only the Dags ship, no image; the bundle must already exist (astro bundle create --name), and the Deployment needs Airflow 3 and Dag deploys. " +
			"Without --name, the dag-bundle of the link deployed to (under [tool.astro.deployments] in pyproject.toml) names the bundle. " +
			"With -o json it publishes astro deploy's result.\n\n" +
			"A non-Dag bundle: a directory of its own, outside any Astro project, PATH or the current directory, uploaded as it is and mounted at --mount-path in Airflow for your Dags to read. It carries no Dags. " +
			"With --delete it removes the bundle mounted at that path instead. " +
			"A bundle's type decides its defaults. With no --type, the type is the first one PATH looks like (" + types + "), else none. " +
			"A dbt project (a directory holding dbt_project.yml) mounts at " + astrodeploy.DbtDefaultMountPathPrefix + "<project name> unless --mount-path says otherwise. " +
			"Any other --type is recorded as a label, with no defaults, so it needs --mount-path. " +
			"With --delete and no bundle at PATH, a mount path below a type's default directory says the type.\n\n" +
			"--deployment takes a link name of the project in the current directory or a Deployment id, and, for a non-Dag bundle, the name of a Deployment in the Workspace. " +
			"astro deploy deploys the project, its image and its Dags. " +
			"To list or change the bundles a Deployment has registered, use astro bundle list, update and delete.",
		// A bundle is deployed from a directory outside any project, so it
		// resolves the project and login itself (bundleTarget), as astro deploy
		// does, instead of following the project here as astro bundle's other
		// commands do: only the root's pre-run runs.
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			return parentPreRun(cmd.Parent(), cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return runDeployBundle(cmd, args, o)
		},
		Example: `  # Deploy this project's Dags to the Dag bundle named nightly
  astro bundle deploy --name nightly --deployment <DEPLOYMENT_ID>

  # Deploy them to the dag-bundle that the prod link sets in pyproject.toml
  astro bundle deploy --deployment prod

  # Deploy the dbt project in the current directory, picking the Deployment from a list
  astro bundle deploy

  # Deploy a dbt project elsewhere to a given Deployment
  astro bundle deploy <PATH> --deployment <DEPLOYMENT_ID>

  # Deploy it without the Cosmos Boost files Cosmos uses to skip parsing the dbt project
  astro bundle deploy <PATH> --deployment <DEPLOYMENT_ID> --cosmos-boost=false

  # Deploy it to a Deployment named analytics in a given Workspace
  astro bundle deploy <PATH> --deployment analytics --workspace <WORKSPACE_ID>

  # Deploy another kind of bundle, which needs a mount path
  astro bundle deploy <PATH> --type <TYPE> --mount-path /usr/local/airflow/<NAME> \
    --deployment <DEPLOYMENT_ID>

  # Remove the dbt project in the current directory from a Deployment
  astro bundle deploy --delete --deployment <DEPLOYMENT_ID>`,
	}, cliout.Optional("PATH"))
	f := cmd.Flags()
	f.StringVarP(&o.name, "name", "n", "", "Name of the Dag bundle to deploy this project's Dags to, run from the project's root. Default: the dag-bundle of the link deployed to, in pyproject.toml. Not valid with PATH or a non-Dag bundle's flags")
	utils.RefuseEmpty(f.Lookup("name"))
	f.BoolVar(&o.noDagsBaseDir, "no-dags-base-dir", false, "Exclude the dags directory prefix from a Dag bundle. Use where sys.path includes the bundle root")
	f.StringVar(&o.mountPath, "mount-path", "", "Path the bundle is mounted at in Airflow, for reference by Dags. Default: the type's, "+astrodeploy.DbtDefaultMountPathPrefix+"<project name> for a dbt project")
	f.StringVar(&o.bundleType, "type", "", "Type of the bundle: "+types+", or any other label, which has no defaults. Default: detected from PATH, else none")
	f.StringVarP(&o.deployment, "deployment", "d", "", "Deployment to deploy to: a link name from the project here, a Deployment id, or, for a non-Dag bundle, a Deployment name")
	f.StringVar(&o.workspace, "workspace", "", "Workspace a Deployment name is looked up in, and whose Deployments are offered when no --deployment is given")
	f.StringVar(&o.description, "description", "", "Description to store on the deploy")
	f.BoolVar(&o.wait, "wait", false, "Wait for the Deployment to become healthy before ending the command")
	f.DurationVar(&o.waitTime, "wait-time", deployWaitTime, "Time to wait for the Deployment to become healthy before ending the command. Can only be used with --wait=true")
	f.BoolVar(&o.cosmosBoost, "cosmos-boost", true, "Generate Cosmos Boost files for a dbt bundle into the upload, so Cosmos skips parsing the dbt project at runtime. --cosmos-boost=false generates none. A project's own deploys take [tool.astro.deploy] cosmos-boost instead")
	f.BoolVar(&o.gitMetadata, "git-metadata", true, "Record the commit the bundle ships, its SHA, branch and URL, when it sits in a git checkout with no uncommitted changes. --git-metadata=false records none")
	f.BoolVar(&o.delete, "delete", false, "Remove the bundle mounted at --mount-path (by default the one PATH's type would mount at) instead of deploying")
	cliout.AddOutputFlag(cmd, &o.output)
	return cmd
}

func runDeployBundle(cmd *cobra.Command, args []string, o *deployBundleOptions) error {
	if cmd.Flags().Changed("wait-time") && !o.wait {
		return cliout.Usage(errors.New("cannot use --wait-time with --wait=false"))
	}
	dagBundle, err := shipsDagBundle(cmd, args, o)
	if err != nil {
		return err
	}
	// A Dag bundle is the project's Dags-only deploy, which writes its own
	// output, so it runs before stray stdout is moved.
	if dagBundle {
		return deployToDagBundle(cmd, o)
	}
	format := o.output
	// The result goes where stdout is now. What the platform code prints on
	// the way (the git note, the archive's) is output text mode has always
	// shown; under json it goes to stderr.
	out := cmd.OutOrStdout()
	defer strayStdoutToStderr(format)()

	path := config.WorkingPath
	if len(args) > 0 {
		path = args[0]
	}
	if o.delete {
		return deleteBundle(cmd, out, path, o)
	}
	return deployBundle(cmd, out, path, o)
}

// nonDagBundleFlags are the flags only a non-Dag bundle reads.
var nonDagBundleFlags = []string{"mount-path", "type", "delete", "cosmos-boost", "git-metadata"}

// shipsDagBundle decides which kind of bundle the run deploys: a Dag bundle
// (true), the project's Dags, or a non-Dag bundle (false), a directory of its
// own.
//
// --name is a Dag bundle, and refuses PATH and every non-Dag bundle's flag,
// as astro bundle create refuses --name with --mount-path. Without it, a run
// at a pyproject.toml project's root with no PATH and none of those flags is
// a Dag bundle too, named by the link's dag-bundle: a non-Dag bundle there
// would be refused as inside a project anyway. Everything else is a non-Dag
// bundle, which --no-dags-base-dir does not apply to.
func shipsDagBundle(cmd *cobra.Command, args []string, o *deployBundleOptions) (bool, error) {
	var nonDag []string
	if len(args) > 0 {
		nonDag = append(nonDag, "PATH")
	}
	for _, name := range nonDagBundleFlags {
		if cmd.Flags().Changed(name) {
			nonDag = append(nonDag, "--"+name)
		}
	}
	if o.name != "" {
		// These two have a Dag bundle's counterpart in the project, so the
		// refusal says where, rather than that they mean nothing here.
		for _, name := range []string{"git-metadata", "cosmos-boost"} {
			if len(nonDag) == 1 && nonDag[0] == "--"+name {
				return false, cliout.UsageNoHelp(fmt.Errorf("cannot use --%[1]s with --name: a Dag bundle deploys the project's Dags, which follow %[1]s under [tool.astro.deploy] in pyproject.toml, as astro deploy's do", name))
			}
		}
		if len(nonDag) > 0 {
			return false, cliout.Usage(fmt.Errorf("cannot use --name with %s: --name deploys this project's Dags to a Dag bundle, and PATH and those flags deploy a non-Dag bundle", strings.Join(nonDag, " or ")))
		}
		return true, nil
	}
	if len(nonDag) == 0 {
		where := utils.Locate(config.WorkingPath)
		if where.AtRoot(config.WorkingPath) {
			if m := where.Loaded(config.WorkingPath); m != nil && !anyLinkSetsDagBundle(m) {
				return false, cliout.UsageNoHelp(errors.New("this is an Astro project, so astro bundle deploy here deploys its Dags to a named Dag bundle: pass --name <bundle>, or set dag-bundle on a link under [tool.astro.deployments] in pyproject.toml. " +
					"To deploy the whole project, run astro deploy. To deploy a non-Dag bundle, pass its directory, outside the project, as PATH"))
			}
			return true, nil
		}
	}
	if cmd.Flags().Changed("no-dags-base-dir") {
		return false, cliout.Usage(errors.New("cannot use --no-dags-base-dir with a non-Dag bundle: it lays out the Dags a Dag bundle (--name) ships"))
	}
	return false, nil
}

// anyLinkSetsDagBundle reports whether a link in m names a dag-bundle.
func anyLinkSetsDagBundle(m *manifest.Manifest) bool {
	for name := range m.Astro.Deployments {
		if m.Astro.Deployments[name].DagBundle != "" {
			return true
		}
	}
	return false
}

// deployToDagBundle ships the project's Dags, and only its Dags, to the Dag
// bundle --name names, else to the deployed link's dag-bundle: the deploy
// astro deploy --dags makes, refused when it would reach the default bundle.
func deployToDagBundle(cmd *cobra.Command, o *deployBundleOptions) error {
	where := utils.Locate(config.WorkingPath)
	if !where.AtRoot(config.WorkingPath) {
		return utils.NoDeployableProject(where)
	}
	// A Dag bundle's target is resolved as astro deploy's is, by link or id;
	// the name lookup is a non-Dag bundle's alone (bundleTarget). A manifest
	// that did not load is deployManifest's to report.
	if d := o.deployment; d != "" && !util.IsCUID(d) {
		if m := where.Loaded(config.WorkingPath); m != nil && !hasLink(m, d) {
			return cliout.UsageNoHelp(fmt.Errorf("--deployment %s is not a link of this project or a Deployment id, which is what a Dag bundle deploy takes. Only a non-Dag bundle is looked up by Deployment name", d))
		}
	}
	return deployManifest(cmd, nil, &where, &manifestDeployOptions{
		deployment:    o.deployment,
		workspace:     o.workspace,
		output:        string(o.output),
		description:   o.description,
		dagsOnly:      true,
		dagBundle:     o.name,
		needDagBundle: true,
		noDagBundleHint: "pass --name <bundle>, or set dag-bundle on the link under [tool.astro.deployments] in pyproject.toml. " +
			"To deploy the Dags to the Deployment's default bundle, run astro deploy --dags",
		noDagsBaseDir: o.noDagsBaseDir,
		wait:          o.wait,
		waitTime:      o.waitTime,
	})
}

// deployBundle uploads the bundle at path.
func deployBundle(cmd *cobra.Command, out io.Writer, path string, o *deployBundleOptions) error {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("bundle path %s does not exist", path)
		}
		return fmt.Errorf("could not access bundle path %s: %w", path, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("bundle path %s is not a directory", path)
	}
	// The walk every deploy decides by: a pyproject.toml project or a 1.x one
	// at or above the bundle path.
	if !utils.Locate(path).None() {
		return fmt.Errorf("bundle path %s is within an Astro project: a non-Dag bundle is a directory of its own. To deploy the project, run astro deploy; to deploy its Dags to a Dag bundle, run astro bundle deploy --name <bundle> from the project's root", path)
	}
	b, err := resolveBundle(cmd, path, o)
	if err != nil {
		return err
	}
	targetID, target, login, err := bundleTarget(cmd, o.deployment, o.workspace, o.output)
	if err != nil {
		return err
	}

	in := &astrodeploy.DeployBundleInput{
		Context:       cmd.Context(),
		BundlePath:    path,
		MountPath:     b.mountPath,
		DeploymentID:  targetID,
		Deployment:    target,
		BundleType:    b.bundleType,
		Description:   o.description,
		AstroV1Client: login.client,
		ErrOut:        cmd.ErrOrStderr(),
		CosmosBoost:   o.cosmosBoost,
		NoGitMetadata: !gitMetadataAllowed(o.gitMetadata),
	}
	if !login.current {
		in.Login = &login.context
	}
	res, err := DeployBundle(in)
	if err != nil {
		return err
	}
	// After the deploy, as a project deploy's recap gives it: a deploy that
	// failed recorded nothing either way.
	if note := gitMetadataOffNote(path, o.gitMetadata); note != "" {
		cliout.Note(cmd.ErrOrStderr(), note)
	}
	bundlePath, err := filepath.Abs(path)
	if err != nil {
		bundlePath = path
	}
	return publishThenWaitWith(cmd, o.output, o.wait, bundleWait(cmd, &login, res.DeploymentID, o.waitTime), func(waitErr error) error {
		r := cliout.Renderer{Format: o.output, Out: out, Err: cmd.ErrOrStderr()}
		return r.Emit(newBundleDeployJSON(&res, &b, bundlePath, o.wait, waitErr), renderBundleUploaded(res.BundleVersion))
	})
}

// deleteBundle removes the bundle mounted at --mount-path, or at the mount
// path the bundle at path would deploy to.
func deleteBundle(cmd *cobra.Command, out io.Writer, path string, o *deployBundleOptions) error {
	b, err := resolveBundle(cmd, path, o)
	if err != nil {
		return err
	}
	targetID, target, login, err := bundleTarget(cmd, o.deployment, o.workspace, o.output)
	if err != nil {
		return err
	}

	in := &astrodeploy.DeleteBundleInput{
		Context:       cmd.Context(),
		MountPath:     b.mountPath,
		DeploymentID:  targetID,
		Deployment:    target,
		BundleType:    b.bundleType,
		Description:   o.description,
		AstroV1Client: login.client,
	}
	if !login.current {
		in.Login = &login.context
	}
	res, err := DeleteBundle(in)
	if err != nil {
		return err
	}
	return publishThenWaitWith(cmd, o.output, o.wait, bundleWait(cmd, &login, res.DeploymentID, o.waitTime), func(waitErr error) error {
		r := cliout.Renderer{Format: o.output, Out: out, Err: cmd.ErrOrStderr()}
		return r.Emit(newBundleDeleteJSON(&res, &b, o.wait, waitErr), renderBundleDeleted(res.MountPath))
	})
}

// resolvedBundle is what a bundle deploy or delete acts on: the type it is
// recorded as, the mount path, and the bundle's name, when its type names
// it.
type resolvedBundle struct {
	bundleType string
	mountPath  string
	name       string
}

// resolveBundle settles the bundle at path, for a deploy and a delete alike.
//
// The type, for a deploy and a delete alike, is --type when given; else the
// first registered type that detects path; else, given a mount path, the
// type whose default directory that mount path is directly below; else
// none. So a deploy and a delete of the same bundle record the same type.
//
// The mount path is --mount-path when given, and then path is not checked:
// --type dbt with a mount path deploys any directory, as 1.x's
// --non-dags-bundle-type dbt did. Otherwise the type checks path and derives
// the mount path from it, which the run says on stderr; a type with no
// default needs --mount-path.
func resolveBundle(cmd *cobra.Command, path string, o *deployBundleOptions) (resolvedBundle, error) {
	bt := astrodeploy.ResolveBundleType(o.bundleType, path)
	if o.bundleType == "" && bt.Name == astrodeploy.BundleTypeNone && o.mountPath != "" {
		if inferred, ok := astrodeploy.BundleTypeForMountPath(o.mountPath); ok {
			bt = inferred
		}
	}
	b := resolvedBundle{bundleType: bt.Name, mountPath: o.mountPath}
	// The name is the bundle's when the mount path is the one this type
	// derives from path: a mount path of its own names some other bundle,
	// or none, and PATH says nothing of it.
	named := func() string {
		if !bt.HasDefaultMountPath() || (bt.Detect != nil && !bt.Detect(path)) {
			return ""
		}
		derived, err := bt.DefaultMountPath(path)
		if err != nil || derived != b.mountPath {
			return ""
		}
		name, err := bt.BundleName(path)
		if err != nil {
			return ""
		}
		return name
	}
	if b.mountPath == "" {
		if !bt.HasDefaultMountPath() {
			return b, cliout.Usage(fmt.Errorf("--mount-path is required for a bundle of type %s: only a %s bundle has a default", bt.Name, strings.Join(astrodeploy.BundleTypeNames(), " or ")))
		}
		if bt.Validate != nil {
			if err := bt.Validate(path); err != nil {
				return b, err
			}
		}
		mountPath, err := bt.DefaultMountPath(path)
		if err != nil {
			return b, err
		}
		b.mountPath = mountPath
		fmt.Fprintf(cmd.ErrOrStderr(), "mount path %s: the default for a %s bundle\n", mountPath, bt.Name)
	}
	b.name = named()
	return b, nil
}

// bundleWait waits for the Deployment under the login the bundle went to.
func bundleWait(cmd *cobra.Command, login *deployLogin, deploymentID string, waitTime time.Duration) func() error {
	return func() error {
		if login.current {
			return waitForBundle(cmd.Context(), cmd.ErrOrStderr(), deploymentID, waitTime, login.client)
		}
		return astrodeploy.WaitForBundleIn(cmd.Context(), cmd.ErrOrStderr(), &login.context, deploymentID, waitTime, login.client)
	}
}

// bundleTarget is the Deployment a bundle deploys to or is deleted from, and
// the login it does so under, the way astro deploy from the same directory
// picks them.
//
// The login: in a pyproject.toml project here whose manifest loads, the
// project's (its Astro host's), for everything; anywhere else, or when the
// manifest does not load, the current context's.
//
// The target: name (--deployment), a link name of the project here, else a
// Deployment id (a CUID), else the name of a Deployment in the workspace
// (deploymentNamed). Without one, the workspace's Deployments are offered
// (workspace, else the login's): only to a run that can be asked, and only on
// the current context's host, as astro deploy offers them. A run that cannot
// be asked (--output json, CI, --non-interactive), is refused as astro
// deploy's is, with kind input_required. read is the Deployment when it was
// picked, so the deploy need not read it again.
func bundleTarget(cmd *cobra.Command, name, workspace string, format cliout.Format) (id string, read *astrov1.Deployment, login deployLogin, err error) {
	// A token for one Workspace acts in no other: refused before a request.
	if err := astrosession.CheckWorkspace(workspace, astrosession.SourceFlag); err != nil {
		return "", nil, login, err
	}
	m := manifestHere()
	domain := ""
	if m != nil {
		domain = m.Astro.LoginDomain()
	}
	login, err = loginForDeploy(cmd.Context(), domain)
	if err != nil {
		return "", nil, login, err
	}

	if name != "" {
		if m != nil && hasLink(m, name) {
			named, _, err := manifestdeploy.ResolveNamed(manifestdeploy.Request{Manifest: m, LinkName: name, WorkspaceID: workspace})
			if err != nil {
				return "", nil, login, cliout.Usage(err)
			}
			return named.DeploymentID, nil, login, nil
		}
		if util.IsCUID(name) {
			return name, nil, login, nil
		}
		projectWorkspace := ""
		if m != nil {
			projectWorkspace = m.Astro.Workspace
		}
		run := astrosession.Resolve(astrosession.Request{Workspace: workspace, Project: projectWorkspace, Login: login.selection(), Domain: login.context.Domain})
		if err := run.Disagrees(); err != nil {
			return "", nil, login, err
		}
		ws := run.Workspace
		dep, err := deploymentNamed(cmd.Context(), name, ws, run.WorkspaceSource, &login)
		if err != nil {
			return "", nil, login, err
		}
		return dep.Id, dep, login, nil
	}

	// A Deployment-scoped ASTRO_API_TOKEN names the one Deployment it can act
	// on, as astro deploy reads it. The token is the current context's login,
	// so it names nothing for a project on another host.
	if run := astrosession.Resolve(astrosession.Request{Login: login.selection(), Domain: login.context.Domain, WantDeployment: true}); run.DeploymentSource == astrosession.SourceToken {
		deployment.NoteTokenDeployment(os.Stderr, run.Deployment)
		return run.Deployment, nil, login, nil
	}
	if format != cliout.FormatText || !mayAsk() {
		return "", nil, login, input.Required(errBundleNoTarget)
	}
	if !login.current {
		return "", nil, login, errPickerOtherHost(login.context.Domain)
	}
	ws, src := workspace, astrosession.SourceFlag
	if ws == "" {
		var t astrosession.Target
		if t, ws, err = coalesceTarget(cmd); err != nil {
			if isWorkspaceRefusal(err) {
				return "", nil, login, err
			}
			return "", nil, login, fmt.Errorf("could not find a valid Workspace: %w", err)
		}
		src = t.WorkspaceSource
	}
	picked, err := deployment.GetDeployment(ws, "", "", deployment.ToChange, nil, deployment.WithWorkspaceSource(login.client, ws, src))
	if err != nil {
		return "", nil, login, err
	}
	return picked.Id, &picked, login, nil
}

// deploymentNamed is the one Deployment called name in workspace ws, listed
// under login. None, or more than one, is an error that says so, naming the
// ids of the ones that share the name.
func deploymentNamed(ctx context.Context, name, ws string, src astrosession.Source, login *deployLogin) (*astrov1.Deployment, error) {
	if ws == "" {
		return nil, cliout.Usage(fmt.Errorf("--deployment %s is not a link of the project here or a Deployment id, and there is no Workspace to look it up by name in: pass --workspace, or the Deployment id", name))
	}
	found, err := deployment.DeploymentsNamed(ctx, name, ws, login.context.Organization, deployment.WithWorkspaceSource(login.client, ws, src))
	if err != nil {
		return nil, err
	}
	switch len(found) {
	case 0:
		// Named wrong, as a link name that is not one would be: a usage
		// mistake, not a failure of the deploy.
		return nil, cliout.UsageNoHelp(fmt.Errorf("no Deployment named %s in %s: pass a Deployment id, a link name of the project here, or the name of a Deployment in that Workspace", name, astrosession.DescribeWorkspace(ws, src)))
	case 1:
		return &found[0], nil
	}
	return nil, &deployment.NameError{Name: name, Workspace: ws, Source: src, Matches: found, Flag: "--deployment"}
}

// errBundleNoTarget is a bundle deploy or delete that names no Deployment and
// cannot be asked for one, in astro deploy's words for the same refusal.
var errBundleNoTarget = errors.New("this deploy names no Deployment and this run cannot be asked: pass --deployment with a Deployment id, a Deployment name, or a link name")

// bundleDeployJSON is what astro bundle deploy --output json publishes: the
// bundle deployed and where. Its deployment, workspace and git keys are the
// ones astro deploy's result uses for the same facts.
type bundleDeployJSON struct {
	Deployment     string `json:"deployment"`
	DeploymentName string `json:"deployment_name"`
	Workspace      string `json:"workspace"`
	// DeployID is the deploy record the upload created on the Deployment.
	DeployID string `json:"deploy_id"`
	// BundleType is the type the bundle deployed as (--type, or detected),
	// BundleName the bundle's name when its type names it (a dbt project's
	// name), and BundlePath the directory bundled, as an absolute path.
	BundleType string `json:"bundle_type"`
	BundleName string `json:"bundle_name,omitempty"`
	BundlePath string `json:"bundle_path"`
	MountPath  string `json:"mount_path"`
	// BundleVersion is the version of the uploaded bundle.
	BundleVersion string `json:"bundle_version"`
	// Waited is true when the run waited for the Deployment to become
	// healthy (--wait), and WaitError says why that wait failed; it is
	// omitted when the wait succeeded or none was asked for.
	Waited    bool           `json:"waited"`
	WaitError string         `json:"wait_error,omitempty"`
	Git       *deployGitJSON `json:"git,omitempty"`
}

func newBundleDeployJSON(res *astrodeploy.BundleDeploy, b *resolvedBundle, bundlePath string, waited bool, waitErr error) bundleDeployJSON {
	return bundleDeployJSON{
		Deployment:     res.DeploymentID,
		DeploymentName: res.DeploymentName,
		Workspace:      res.WorkspaceID,
		DeployID:       res.DeployID,
		BundleType:     b.bundleType,
		BundleName:     b.name,
		BundlePath:     bundlePath,
		MountPath:      res.MountPath,
		BundleVersion:  res.BundleVersion,
		Waited:         waited,
		WaitError:      errText(waitErr),
		Git:            bundleGitJSON(res.Git),
	}
}

// bundleDeleteJSON is what astro bundle deploy --delete --output json
// publishes: the bundle it removed from the Deployment. Astro removes the
// files as the Deployment takes the deploy, which a wait (waited, and
// wait_error when it failed) watches for. workspace is the Deployment's,
// omitted when the Deployment was named and so never read.
type bundleDeleteJSON struct {
	Action     string `json:"action"`
	Deployment string `json:"deployment"`
	Workspace  string `json:"workspace,omitempty"`
	DeployID   string `json:"deploy_id"`
	BundleType string `json:"bundle_type"`
	// BundleName is the name of the bundle at PATH when its type names it,
	// omitted when the delete was given a mount path and no bundle.
	BundleName string `json:"bundle_name,omitempty"`
	MountPath  string `json:"mount_path"`
	Waited     bool   `json:"waited"`
	WaitError  string `json:"wait_error,omitempty"`
}

func newBundleDeleteJSON(res *astrodeploy.BundleDelete, b *resolvedBundle, waited bool, waitErr error) bundleDeleteJSON {
	return bundleDeleteJSON{
		Action:     "deleted",
		Deployment: res.DeploymentID,
		Workspace:  res.WorkspaceID,
		DeployID:   res.DeployID,
		BundleType: b.bundleType,
		BundleName: b.name,
		MountPath:  res.MountPath,
		Waited:     waited,
		WaitError:  errText(waitErr),
	}
}

// bundleGitJSON is the commit a bundle deploy recorded, as a deploy result
// publishes it; nil when it recorded none.
func bundleGitJSON(g *astrodeploy.BundleGit) *deployGitJSON {
	if g == nil {
		return nil
	}
	return &deployGitJSON{CommitSHA: g.CommitSHA, Branch: g.Branch, CommitURL: g.CommitURL}
}

// renderBundleUploaded is the text a finished bundle upload has always
// printed.
func renderBundleUploaded(version string) func(io.Writer) error {
	return cliout.Text(func(b *bufio.Writer) {
		fmt.Fprintf(b, "Uploaded bundle version %s to Astro\n", version)
	})
}

func renderBundleDeleted(mountPath string) func(io.Writer) error {
	return cliout.Text(func(b *bufio.Writer) {
		fmt.Fprintf(b, "Requested bundle delete for mount path %s from Astro\n", mountPath)
	})
}

// publishThenWait publishes a bundle deploy's or delete's result and, with
// --wait, waits for the Deployment to take it (waitFor). publish is handed
// the wait's failure, nil when it succeeded or there was no wait.
//
// The order depends on the format. In text the result comes first, as it
// always has, so a person sees the upload succeed before the wait begins;
// the wait's progress goes to stderr, and its failure is the run's error.
// Under json the one object is the last thing the run writes, after the wait
// it reports on. A wait that fails there still publishes the result, saying
// why, because the upload happened and a script needs its deploy id and
// version, and then exits 1 (failedAfterResult).
func publishThenWaitWith(cmd *cobra.Command, format cliout.Format, wait bool, waitFor func() error, publish func(waitErr error) error) error {
	waitDone := func() error {
		if !wait {
			return nil
		}
		return waitFor()
	}
	if format == cliout.FormatJSON {
		waitErr := waitDone()
		if err := publish(waitErr); err != nil {
			// The write failed, so stdout is what broke: the root must not
			// try to write the error object there too. failedAfterResult
			// marks it shown and puts the words on stderr, the write's
			// failure first and the wait's after it, so neither hides the
			// other.
			return failedAfterResult(cmd, format, errors.Join(err, waitErr))
		}
		return failedAfterResult(cmd, format, waitErr)
	}
	if err := publish(nil); err != nil {
		return err
	}
	return waitDone()
}

// errText is err's message, or "" for nil.
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
