package config

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"github.com/spf13/afero"
	"github.com/spf13/viper"

	"github.com/astronomer/astro-cli/pkg/fileutil"
	"github.com/astronomer/astro-cli/pkg/logger"
)

const (
	CloudPlatform    = "cloud"
	SoftwarePlatform = "software"
	PrPreview        = "prprievew"

	// configVersionKey records which schema migrations a config file has been through.
	// Its absence means the file was written before the CLI stopped serializing its
	// defaults, and is what licenses the one-time cleanup in migrateHomeConfig.
	configVersionKey     = "config_version"
	currentConfigVersion = 1

	// PostgresTagDefault is the postgres image tag new projects are created with, and
	// PostgresRepositoryDefault the image it is a tag of.
	PostgresTagDefault        = "15"
	PostgresRepositoryDefault = "docker.io/postgres"

	localhostDomain = "localhost"
	cloudDomain     = "cloud"
	houstonDomain   = "houston"

	configCreateHomeErrorMsg = "Error creating default config in home dir: %s"
	configReadErrorMsg       = "Error reading config in home dir: %s\n"
)

var (
	// ConfigFileName is the name of the config files (home / project)
	ConfigFileName = "config"
	// ConfigFileType is the config file extension
	ConfigFileType = "yaml"
	// ConfigFileNameWithExt is the config filename with extension
	ConfigFileNameWithExt = fmt.Sprintf("%s.%s", ConfigFileName, ConfigFileType)
	// ConfigDir is the directory for astro files
	ConfigDir = ".astro"

	// HomePath is the path to a users home directory
	HomePath, _ = fileutil.GetHomeDir()
	// HomeConfigPath is the path to the users global config directory
	HomeConfigPath = filepath.Join(HomePath, ConfigDir)
	// HomeConfigFile is the global config file
	HomeConfigFile = filepath.Join(HomeConfigPath, ConfigFileNameWithExt)

	// WorkingPath is the path to the working directory
	WorkingPath, _ = fileutil.GetWorkingDir()

	// CFGStrMap maintains string to cfg mapping
	CFGStrMap = make(map[string]cfg)

	// CFG Houses configuration meta
	CFG = cfgs{
		CloudAPIProtocol:        newCfg("cloud.api.protocol", "https"),
		CloudAPIPort:            newCfg("cloud.api.port", "443"),
		CloudWSProtocol:         newCfg("cloud.api.ws_protocol", "wss"),
		CloudAPIToken:           newCfg("cloud.api.token", ""),
		Context:                 newCfg("context", ""),
		Contexts:                newCfg("contexts", ""),
		DockerCommand:           newCfg("container.binary", ""),
		LocalCore:               newCfg("local.core", "http://localhost:8888"),
		LocalRegistry:           newCfg("local.registry", "localhost:5555"),
		LocalHouston:            newCfg("local.houston", ""),
		LocalPlatform:           newCfg("local.platform", CloudPlatform),
		PostgresUser:            newCfg("postgres.user", "postgres"),
		PostgresPassword:        newCfg("postgres.password", "postgres"),
		PostgresHost:            newCfg("postgres.host", "postgres"),
		PostgresPort:            newCfg("postgres.port", "5432"),
		PostgresRepository:      newCfg("postgres.repository", PostgresRepositoryDefault),
		PostgresTag:             newCfg("postgres.tag", PostgresTagDefault),
		ProjectDeployment:       newCfg("project.deployment", ""),
		ProjectName:             newCfg("project.name", ""),
		ProjectWorkspace:        newCfg("project.workspace", ""),
		WebserverPort:           newCfg("webserver.port", "8080"),
		APIServerPort:           newCfg("api-server.port", "8080"),
		AirflowExposePort:       newCfg("airflow.expose_port", "false"),
		ShowWarnings:            newCfg("show_warnings", "true"),
		Verbosity:               newCfg("verbosity", "warning"),
		HoustonDialTimeout:      newCfg("houston.dial_timeout", "10"),
		HoustonSkipVerifyTLS:    newCfg("houston.skip_verify_tls", "false"),
		DuplicateImageVolumes:   newCfg("duplicate_volumes", "true"),
		SkipParse:               newCfg("skip_parse", "false"),
		Interactive:             newCfg("interactive", "false"),
		PageSize:                newCfg("page_size", "20"),
		UpgradeMessage:          newCfg("upgrade_message", "true"),
		DisableAstroRun:         newCfg("disable_astro_run", "false"),
		AutoSelect:              newCfg("auto_select", "false"),
		MachineCPU:              newCfg("machine.cpu", "2"),
		MachineMemory:           newCfg("machine.memory", "4096"),
		ShaAsTag:                newCfg("sha_as_tag", "false"),
		RuffImage:               newCfg("ruff.image", "ghcr.io/astral-sh/ruff:latest"),
		RemoteClientRegistry:    newCfg("remote.client_registry", ""),
		RemoteBaseImageRegistry: newCfg("remote.base_image_registry", "images.astronomer.cloud"),
		DeployGitMetadata:       newCfg("deploy.git_metadata", "true"),
		DevMode:                 newCfg("dev.mode", "docker"),
		DevBuildSecrets:         newCfg("dev.build_secrets", ""),
		TelemetryEnabled:        newCfg("telemetry.enabled", "true"),
		TelemetryAnonymousID:    newCfg("telemetry.anonymous_id", ""),
		TelemetryNoticeShown:    newCfg("telemetry.notice_shown", ""),
		ProxyPort:               newCfg("proxy.port", "6563"),
		OttoAutoUpdate:          newCfg("otto.auto_update", "true"),
		CosmosBoostPreDeploy:    newCfg("cosmos_boost.pre_deploy", "true"),
	}

	// viperHome is the viper object in the users home directory
	viperHome *viper.Viper
	// viperProject is the viper object in a project directory
	viperProject *viper.Viper
	// createConfigPath dir path, file path
	dirPerm  os.FileMode = 0o775
	filePerm os.FileMode = 0o600
)

// InitConfig initializes the config files
func InitConfig(fs afero.Fs) {
	initHome(fs)
	initProject(fs)
	registerValidators()
}

// Init viper for config file in home directory
func initHome(fs afero.Fs) {
	viperHome = viper.New()
	viperHome.SetFs(fs)
	viperHome.SetConfigName(ConfigFileName)
	viperHome.SetConfigType(ConfigFileType)

	configPath := os.Getenv("ASTRO_HOME")
	if configPath != "" {
		HomeConfigPath = filepath.Join(configPath, ConfigDir)
		HomeConfigFile = filepath.Join(HomeConfigPath, ConfigFileNameWithExt)
	} else {
		HomeConfigPath = filepath.Join(HomePath, ConfigDir)
		HomeConfigFile = filepath.Join(HomeConfigPath, ConfigFileNameWithExt)
	}
	viperHome.SetConfigFile(HomeConfigFile)

	// If home config does not exist, create it
	homeConfigExists, _ := fileutil.Exists(HomeConfigFile, fs)
	if !homeConfigExists {
		// Stamped on creation, so a file this version wrote is never rescanned.
		viperHome.Set(configVersionKey, currentConfigVersion)
		err := CreateConfig(viperHome, fs, HomeConfigPath, HomeConfigFile)
		if err != nil {
			fmt.Printf(configCreateHomeErrorMsg, err)
			return
		}
	}

	// Read in home config
	err := viperHome.ReadInConfig()
	if err != nil {
		fmt.Printf(configReadErrorMsg, err)
		return
	}

	migrateHomeConfig(fs)
}

// supersededDefaults lists values a setting shipped as its default before the current
// one. A config file written by an older CLI carries the default of its day, so the
// current value alone is not enough to recognize one.
var supersededDefaults = map[string][]string{
	CFG.PostgresTag.Path: {"12.6"},
	// 1.45.x saved every default, so its home config carries the old "false".
	CFG.CosmosBoostPreDeploy.Path: {"false"},
}

// migrateHomeConfig runs once against a config file written before the CLI stopped
// handing its defaults to viper, which serialized them into every file it created.
// Those entries are indistinguishable from a deliberate choice, so they freeze whatever
// the default was on the day the file appeared and no later change to a default ever
// reaches the user.
//
// Removing an entry that still matches a shipped default changes nothing about what the
// CLI does today — the same value comes back from the default — and lets that setting
// follow the default again. The file is then stamped so this never runs against it a
// second time, and anything the user sets from here on is theirs for good.
func migrateHomeConfig(fs afero.Fs) {
	if !configExists(viperHome) || viperHome.GetInt(configVersionKey) >= currentConfigVersion {
		return
	}

	settings := viperHome.AllSettings()
	for _, cfg := range CFGStrMap {
		// Only defaults viper was given could have been written out, and it was only
		// given the non-empty ones.
		if cfg.Default == "" || !viperHome.IsSet(cfg.Path) {
			continue
		}
		current := viperHome.GetString(cfg.Path)
		if current == cfg.Default || slices.Contains(supersededDefaults[cfg.Path], current) {
			deleteNested(settings, cfg.Path)
		}
	}
	settings[configVersionKey] = currentConfigVersion

	stamped := viper.New()
	stamped.SetFs(fs)
	if err := stamped.MergeConfigMap(settings); err != nil {
		logger.Debugf("could not migrate the config file: %s", err)
		return
	}
	if err := saveConfig(stamped, HomeConfigFile); err != nil {
		// An unwritable config is not worth interrupting the command for; the only
		// cost is that the migration is attempted again next time.
		logger.Debugf("could not write the migrated config file: %s", err)
		return
	}
	if err := viperHome.ReadInConfig(); err != nil {
		logger.Debugf("could not re-read the migrated config file: %s", err)
	}
}

// deleteNested removes a dotted key from a settings map, along with any parent left
// empty by the removal.
func deleteNested(settings map[string]any, path string) {
	keys := strings.Split(path, ".")
	if len(keys) == 1 {
		delete(settings, keys[0])
		return
	}

	child, ok := settings[keys[0]].(map[string]any)
	if !ok {
		return
	}
	deleteNested(child, strings.Join(keys[1:], "."))
	if len(child) == 0 {
		delete(settings, keys[0])
	}
}

// Init viper for config file in project directory
// If project config does not exist, just exit
func initProject(fs afero.Fs) {
	// Set up viper object for project config
	viperProject = viper.New()
	viperProject.SetFs(fs)
	viperProject.SetConfigName(ConfigFileName)
	viperProject.SetConfigType(ConfigFileType)

	// Construct the path to the config file
	workingConfigPath := filepath.Join(WorkingPath, ConfigDir)

	workingConfigFile := filepath.Join(workingConfigPath, ConfigFileNameWithExt)

	// If path is empty or config file does not exist, just return
	workingConfigExists, _ := fileutil.Exists(workingConfigFile, fs)
	if workingConfigPath == "" || workingConfigPath == HomeConfigPath || !workingConfigExists {
		return
	}

	// Add the path we discovered
	viperProject.SetConfigFile(workingConfigFile)

	// Read in project config
	readErr := viperProject.ReadInConfig()
	if readErr != nil {
		fmt.Printf(configReadErrorMsg, readErr)
	}
}

// CreateProjectConfig creates a project config file
func CreateProjectConfig(projectPath string) {
	projectConfigDir := filepath.Join(projectPath, ConfigDir)
	projectConfigFile := filepath.Join(projectConfigDir, ConfigFileNameWithExt)

	err := CreateConfig(viperProject, afero.NewOsFs(), projectConfigDir, projectConfigFile)
	if err != nil {
		fmt.Printf(configCreateHomeErrorMsg, err)
		return
	}

	// Add the new file
	viperProject.SetConfigFile(projectConfigFile)
}

// configExists returns a boolean indicating if the config is backed by a file
func configExists(v *viper.Viper) bool {
	return v.ConfigFileUsed() != ""
}

// CreateConfig creates a config file in the given directory
func CreateConfig(v *viper.Viper, fs afero.Fs, path, file string) error {
	err := fs.MkdirAll(path, dirPerm)
	if err != nil {
		return fmt.Errorf("error creating config directory: %w", err)
	}

	f, err := fs.Create(file)
	if err != nil {
		return fmt.Errorf("error creating config file: %w", err)
	}
	// Close it now: an open handle keeps the file locked on Windows, so
	// nothing could remove or rename the project until the process exits.
	if err := f.Close(); err != nil {
		return fmt.Errorf("error creating config file: %w", err)
	}
	err = fs.Chmod(file, filePerm)
	if err != nil {
		return fmt.Errorf("error creating config file: %w", err)
	}

	return saveConfig(v, file)
}

// ProjectConfigExists returns a boolean indicating if a project config file exists
func ProjectConfigExists() bool {
	return configExists(viperProject)
}

// IsProjectDir returns a boolean depending on if path is a valid project dir
func IsProjectDir(path string) (bool, error) {
	configPath := filepath.Join(path, ConfigDir)
	configFile := filepath.Join(configPath, ConfigFileNameWithExt)

	// Home directory is not a project directory
	if IsHomeDir(path) {
		return false, nil
	}

	return fileutil.Exists(configFile, nil)
}

// IsHomeDir reports whether path is HomePath: the same spelling once cleaned,
// or, when both can be read, the same directory under another one (a trailing
// slash, a symlink, a Windows short name).
func IsHomeDir(path string) bool {
	if path == "" || HomePath == "" {
		return false
	}
	if filepath.Clean(path) == filepath.Clean(HomePath) {
		return true
	}
	a, errA := os.Stat(path)
	b, errB := os.Stat(HomePath)
	return errA == nil && errB == nil && os.SameFile(a, b)
}

// IsWithinProjectDir returns true if the path is at or within an Astro project directory
func IsWithinProjectDir(path string) (bool, error) {
	dir, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return false, err
	}
	for {
		isProjectDir, err := IsProjectDir(dir)
		if err != nil {
			return false, err
		}
		if isProjectDir {
			return true, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false, nil
		}
		dir = parent
	}
}

// saveConfig serializes viper writes under an exclusive OS-level file lock.
// viper.WriteConfigAs has no locking, so concurrent astro invocations can
// interleave writes and corrupt ~/.astro/config.yaml.
//
// The `<file>.lock` sidecar is only ever a handle for flock — the OS releases
// the lock when the holding process exits regardless of whether the file is
// deleted, so a stale `.lock` file on disk is never itself a problem.
func saveConfig(v *viper.Viper, file string) error {
	// flock.Lock opens the sidecar file, which fails with ENOENT if the parent
	// dir hasn't been created yet. viper.WriteConfigAs creates the parent on
	// its own, but we need the lock held before we write — so do it upfront.
	if err := os.MkdirAll(filepath.Dir(file), dirPerm); err != nil {
		return fmt.Errorf("creating config dir: %w", err)
	}

	lockFile := file + ".lock"
	lock := flock.New(lockFile)

	ctx, cancel := context.WithTimeout(context.Background(), lockTimeout)
	defer cancel()
	locked, err := lock.TryLockContext(ctx, lockRetryInterval)
	if err != nil {
		return fmt.Errorf("acquiring config lock %s: %w", lockFile, err)
	}
	if !locked {
		return fmt.Errorf("timed out after %s waiting for config lock %s — another astro process is holding it; wait for it to finish or kill it", lockTimeout, lockFile)
	}
	defer func() { _ = lock.Unlock() }()

	if err := v.WriteConfigAs(file); err != nil {
		return fmt.Errorf("error saving config: %w", err)
	}
	return nil
}

const (
	lockTimeout       = 10 * time.Second
	lockRetryInterval = 100 * time.Millisecond
)
