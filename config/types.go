package config

import (
	"strconv"
	"sync"

	"github.com/astronomer/astro-cli/pkg/logger"
)

// ValidatorFunc is a function that validates a configuration value
type ValidatorFunc func(value string) error

// cfg defines settings a single configuration setting can have
type cfg struct {
	Path      string
	Default   string
	validator ValidatorFunc
}

// cfgs houses all configurations for an astro project
type cfgs struct {
	CloudAPIProtocol        cfg
	CloudAPIPort            cfg
	CloudWSProtocol         cfg
	CloudAPIToken           cfg
	Context                 cfg
	Contexts                cfg
	DockerCommand           cfg
	LocalAstro              cfg
	LocalCore               cfg
	LocalPublicAstro        cfg
	LocalRegistry           cfg
	LocalHouston            cfg
	LocalPlatform           cfg
	DuplicateImageVolumes   cfg
	PostgresUser            cfg
	PostgresPassword        cfg
	PostgresHost            cfg
	PostgresPort            cfg
	PostgresRepository      cfg
	PostgresTag             cfg
	ProjectName             cfg
	ProjectDeployment       cfg
	ProjectWorkspace        cfg
	WebserverPort           cfg
	APIServerPort           cfg
	AirflowExposePort       cfg
	ShowWarnings            cfg
	Verbosity               cfg
	HoustonDialTimeout      cfg
	HoustonSkipVerifyTLS    cfg
	SkipParse               cfg
	Interactive             cfg
	PageSize                cfg
	AuditLogs               cfg
	UpgradeMessage          cfg
	DisableAstroRun         cfg
	AutoSelect              cfg
	MachineCPU              cfg
	MachineMemory           cfg
	ShaAsTag                cfg
	RuffImage               cfg
	RemoteClientRegistry    cfg
	RemoteBaseImageRegistry cfg
	DeployGitMetadata       cfg
	DevMode                 cfg
	DevBuildSecrets         cfg
	TelemetryEnabled        cfg
	TelemetryAnonymousID    cfg
	TelemetryNoticeShown    cfg
	ProxyPort               cfg
	OttoAutoUpdate          cfg
	CosmosBoostPreDeploy    cfg
}

// Creates a new cfg struct
func newCfg(path, dflt string) cfg {
	ncfg := cfg{
		Path:    path,
		Default: dflt,
	}
	CFGStrMap[path] = ncfg
	return ncfg
}

// SetHomeString sets a string value in home config
func (c cfg) SetHomeString(value string) error {
	if !configExists(viperHome) {
		return nil
	}
	viperHome.Set(c.Path, value)
	err := saveConfig(viperHome, HomeConfigFile)
	if err != nil {
		return err
	}
	return nil
}

// SetProjectString sets a string value in project config
func (c cfg) SetProjectString(value string) error {
	if !configExists(viperProject) {
		return nil
	}
	viperProject.Set(c.Path, value)
	err := saveConfig(viperProject, viperProject.ConfigFileUsed())
	if err != nil {
		return err
	}
	return nil
}

// GetString will return the requested config, check working dir and fallback to home
func (c cfg) GetString() string {
	if configExists(viperProject) && viperProject.IsSet(c.Path) {
		return c.GetProjectString()
	}
	return c.GetHomeString()
}

// GetBool will return the requested config, check working dir and fallback to home
func (c cfg) GetBool() bool {
	if configExists(viperProject) && viperProject.IsSet(c.Path) {
		return viperProject.GetBool(c.Path)
	}
	if viperHome.IsSet(c.Path) {
		return viperHome.GetBool(c.Path)
	}
	b, _ := strconv.ParseBool(c.Default)
	return b
}

var warnedProjectOnly sync.Map

// GetHomeOnlyString returns GetHomeString, warning once if the project file sets this config
func (c cfg) GetHomeOnlyString() string {
	c.warnIfProjectSets()
	return c.GetHomeString()
}

// GetHomeOnlyBool returns the config from the home file only, warning once if the project file sets it
func (c cfg) GetHomeOnlyBool() bool {
	c.warnIfProjectSets()
	if viperHome.IsSet(c.Path) {
		return viperHome.GetBool(c.Path)
	}
	b, _ := strconv.ParseBool(c.Default)
	return b
}

func (c cfg) warnIfProjectSets() {
	if !configExists(viperProject) || !viperProject.IsSet(c.Path) {
		return
	}
	if _, warned := warnedProjectOnly.LoadOrStore(c.Path, true); !warned {
		logger.Warnf("%s is read from the global config only; the value in this project's config is ignored. Set it with: astro config set -g %s <value>", c.Path, c.Path)
	}
}

// GetInt will return the integer value of requested config, check working dir and fallback to home
func (c cfg) GetInt() int {
	if configExists(viperProject) && viperProject.IsSet(c.Path) {
		return viperProject.GetInt(c.Path)
	}
	if viperHome.IsSet(c.Path) {
		return viperHome.GetInt(c.Path)
	}
	n, _ := strconv.Atoi(c.Default)
	return n
}

// GetProjectString will return a project config
func (c cfg) GetProjectString() string {
	return viperProject.GetString(c.Path)
}

// GetHomeString will return the config from the home file, or this setting's default
// when the file does not set it. Defaults are resolved here rather than being handed
// to viper, because viper serializes its defaults into the file it writes — which
// would freeze today's default on disk and stop the CLI ever changing it.
func (c cfg) GetHomeString() string {
	if !viperHome.IsSet(c.Path) {
		return c.Default
	}
	return viperHome.GetString(c.Path)
}

// RegisterValidator registers a validation function for this config
func (c *cfg) RegisterValidator(fn ValidatorFunc) {
	c.validator = fn
}

// Validate validates a value using the registered validator
func (c cfg) Validate(value string) error {
	if c.validator != nil {
		return c.validator(value)
	}
	return nil
}
