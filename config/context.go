package config

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/astronomer/astro-cli/pkg/ansi"
	"github.com/astronomer/astro-cli/pkg/domainutil"
	"github.com/astronomer/astro-cli/pkg/secrets"
)

var (
	ErrCtxConfigErr = errors.New("context config invalid, no domain specified")
	// ErrContextNotExist is returned for a context the config does not hold,
	// including when there is no config at all.
	ErrContextNotExist = errors.New("context does not exist")

	ErrGetHomeString = errors.New("no context set; run astro login and try again")
	ErrNotConnected  = errors.New("not connected to Astro; run astro login and try again")
	errNotLoginField = errors.New("only a login field is shared across a tenant")
)

const (
	contextsKey = "contexts"
)

// Contexts holds all available Context structs in a map
type Contexts struct {
	Contexts map[string]Context `mapstructure:"contexts"`
}

// Context represents a single context
type Context struct {
	Domain              string `mapstructure:"domain"`
	Organization        string `mapstructure:"organization"`
	OrganizationProduct string `mapstructure:"organization_product"`
	Workspace           string `mapstructure:"workspace"`
	LastUsedWorkspace   string `mapstructure:"last_used_workspace"`
	Token               string `mapstructure:"token"`
	RefreshToken        string `mapstructure:"refreshtoken"`
	UserEmail           string `mapstructure:"user_email"`
	AuthDomain          string `mapstructure:"auth_domain"`
	AuthClientID        string `mapstructure:"auth_client_id"`
	// APIHost is the host of the Astro API for a domain other than
	// astronomer.io, which astro login found and saved. A context with one is
	// an Astro context.
	APIHost string `mapstructure:"api_host"`
}

var loginFields = []string{"token", "refreshtoken", "expiresin", "user_email"}

// GetCurrentContext looks up current context and gets corresponding Context struct
func GetCurrentContext() (Context, error) {
	c := Context{}
	var err error
	c.Domain, err = GetCurrentDomain()
	if err != nil {
		return Context{}, err
	}
	return c.GetContext()
}

// CurrentWorkspace is the current context's workspace, read as
// CurrentContextWithoutLogin reads the context: from the home config, with an
// environment login's own workspace over it, as GetCurrentContext gives it,
// and with its errors, but never resolving the login, so it reads no keyring
// or vault, rewrites no config and prints nothing. "" with no error when the
// context sets none.
func CurrentWorkspace() (string, error) {
	c, err := CurrentContextWithoutLogin()
	if err != nil {
		return "", err
	}
	return c.Workspace, nil
}

// GetCurrentDomain returns the currently configured astro domain, or an error
// if one is not set. It is token-aware: in a run with ASTRO_API_TOKEN applied
// (an environment login is held) it is that login's host, whatever the saved
// current context or ASTRO_DOMAIN say. Callers that want the saved pointer, as
// `astro context list` and `astro context switch` do, run before any login is
// held and read it as it is.
func GetCurrentDomain() (string, error) {
	// An environment login (ASTRO_API_TOKEN) holds the host the run is on,
	// ahead of ASTRO_DOMAIN and the saved current context.
	if domain := environmentLoginDomain(); domain != "" {
		return domain, nil
	}
	var domain string
	if domain = os.Getenv("ASTRO_DOMAIN"); domain == "" {
		if domain = CFG.Context.GetHomeString(); domain == "" {
			return "", ErrGetHomeString
		}
	}
	return domain, nil
}

// ResetCurrentContext reset the current context and is used when someone logs out
func ResetCurrentContext() error {
	return CFG.Context.SetHomeString("")
}

// ResetCurrentContextFor unsets the saved current context when it is domain,
// for a logout from domain. It compares against the saved context, the one
// ResetCurrentContext clears, not GetCurrentDomain, which prefers
// ASTRO_DOMAIN: a logout from the domain ASTRO_DOMAIN names leaves another
// saved selection alone, and a logout from the saved one clears it whatever
// ASTRO_DOMAIN names.
func ResetCurrentContextFor(domain string) error {
	if saved := CFG.Context.GetHomeString(); saved == "" || saved != domain {
		return nil
	}
	return ResetCurrentContext()
}

// GetContextKey allows a context domain to be used without interfering
// with viper's dot (.) notation for fetching configs by replacing with underscores (_)
func (c *Context) GetContextKey() (string, error) {
	if c.Domain == "" {
		return "", ErrCtxConfigErr
	}

	return strings.Replace(c.Domain, ".", "_", -1), nil
}

// ContextExists checks if a context struct exists in config
// based on Context.Domain
// Returns a boolean indicating whether or not context exists
func (c *Context) ContextExists() bool {
	key, err := c.GetContextKey()
	if err != nil {
		return false
	}

	return viperHome.IsSet(contextsKey+"."+key) || heldEnvironmentLogin(key)
}

// GetContext gets the full context from the specified Context receiver struct
// Returns based on Domain prop
func (c *Context) GetContext() (Context, error) {
	key, err := c.GetContextKey()
	if err != nil {
		return *c, err
	}

	if !c.ContextExists() {
		return *c, ErrNotConnected
	}
	err = viperHome.UnmarshalKey(contextsKey+"."+key, &c)
	if err != nil {
		return *c, err
	}
	// The environment's login needs nothing from the vault, so a command run
	// with one never waits on the keyring for a login it does not use.
	if l, ok := envLogin(key); ok {
		applyEnvironmentLogin(&l, c)
		return *c, nil
	}
	resolveLogin(key, c)
	return *c, nil
}

// ListContexts returns every context in the global config, without their
// logins: Token and RefreshToken are empty. Reading a login can reach the OS
// keyring; GetContext returns one context with its login.
func ListContexts() (Contexts, error) {
	var c Contexts
	err := viperHome.Unmarshal(&c)
	if err != nil {
		return c, err
	}
	for key := range c.Contexts {
		ctx := c.Contexts[key]
		ctx.Token, ctx.RefreshToken = "", ""
		c.Contexts[key] = ctx
	}
	return c, nil
}

// SetContext saves Context to the config
func (c *Context) SetContext() error {
	key, err := c.GetContextKey()
	if err != nil {
		return err
	}

	login := saveContextLogin(key, secrets.Login{Token: c.Token, RefreshToken: c.RefreshToken})
	saved := viperHome.GetStringMap(contextsKey + "." + key)
	selected := func(field, value string) string {
		if writesEnvironmentField(key, field, value) {
			return stringField(saved, field)
		}
		return value
	}
	workspace, lastUsed := c.Workspace, c.Workspace
	if writesEnvironmentField(key, "workspace", c.Workspace) {
		workspace, lastUsed = stringField(saved, "workspace"), stringField(saved, "last_used_workspace")
	}
	context := map[string]interface{}{
		"token":                login.Token,
		"domain":               c.Domain,
		"organization":         selected("organization", c.Organization),
		"organization_product": selected("organization_product", c.OrganizationProduct),
		"workspace":            workspace,
		"last_used_workspace":  lastUsed,
		"refreshtoken":         login.RefreshToken,
		"user_email":           c.UserEmail,
		"auth_domain":          c.AuthDomain,
		"auth_client_id":       c.AuthClientID,
	}
	// A context rewritten without the API host keeps the one login found.
	if apiHost := cmp.Or(c.APIHost, stringField(saved, "api_host")); apiHost != "" {
		context["api_host"] = apiHost
	}

	viperHome.Set(contextsKey+"."+key, context)
	err = saveConfig(viperHome, HomeConfigFile)
	if err != nil {
		return err
	}

	return nil
}

// SetContextKey saves a single context key value pair
func (c *Context) SetContextKey(key, value string) error {
	cKey, err := c.GetContextKey()
	if err != nil {
		return err
	}
	return setContextField(cKey, key, value)
}

// SetSharedContextKey saves a login field to this context and to every other
// context on its identity provider tenant, in the same write, so a login to one
// host on the tenant is a login to all of them. Only a login that any host on the tenant
// can use belongs here; a token for this host alone goes through SetContextKey.
func (c *Context) SetSharedContextKey(key, value string) error {
	cKey, err := c.GetContextKey()
	if err != nil {
		return err
	}
	return shareContextField(cKey, key, value)
}

// SetSharedExpiresIn is SetExpiresIn for a login shared across the tenant, as
// SetSharedContextKey is for SetContextKey.
func (c *Context) SetSharedExpiresIn(value int64) error {
	cKey, err := c.GetContextKey()
	if err != nil {
		return err
	}
	return shareContextField(cKey, "expiresin", time.Now().Add(time.Duration(value)*time.Second))
}

// SetSharedLogin saves a whole login (access token, refresh token, expiry in
// seconds from now, and email) to this context and to every other context on
// its tenant, in one config save. Four SetShared* calls are four saves, and a
// failure part way leaves a new access token beside the retired refresh token.
func (c *Context) SetSharedLogin(token, refreshToken string, expiresIn int64, userEmail string) error {
	cKey, err := c.GetContextKey()
	if err != nil {
		return err
	}
	expiresAt := time.Now().Add(time.Duration(expiresIn) * time.Second)
	for _, key := range append([]string{cKey}, contextKeysSharingLogin(cKey)...) {
		// One vault write for the pair, so a failure between two can never
		// leave the new access token beside the old refresh token.
		fields := saveContextLogin(key, secrets.Login{Token: token, RefreshToken: refreshToken})
		putContextField(key, tokenField, fields.Token)
		putContextField(key, refreshTokenField, fields.RefreshToken)
		putContextField(key, "expiresin", expiresAt)
		putContextField(key, "user_email", userEmail)
	}
	return saveConfig(viperHome, HomeConfigFile)
}

// unsavedSelectionNote tells a person that a selection (a workspace or
// organization switch) made under ASTRO_API_TOKEN, on a host with no saved
// context, was not saved. A var so a test reads it.
var unsavedSelectionNote = func(cKey, field string) {
	fmt.Fprintf(os.Stderr, "%s the %s selected in this ASTRO_API_TOKEN run was not saved: there is no saved login for %s, and runs with a token do not change saved logins.\n", ansi.NoteLabel(os.Stderr), strings.ReplaceAll(field, "_", " "), strings.ReplaceAll(cKey, "_", "."))
}

// existsOnlyForEnvironmentLogin reports whether the context under cKey exists
// for this run only because an environment login is held for it: nothing is
// saved for it.
func existsOnlyForEnvironmentLogin(cKey string) bool {
	return !viperHome.IsSet(contextsKey+"."+cKey) && heldEnvironmentLogin(cKey)
}

// setContextField updates one field in one context and persists the config.
func setContextField(cKey, field string, value interface{}) error {
	field = strings.ToLower(field)
	if existsOnlyForEnvironmentLogin(cKey) {
		// A token run's context on a host with no saved context is the
		// token's login in memory. A selection written to it would save a
		// partial entry for a host nobody logged in to, and a token run never
		// changes saved contexts, so it is not saved.
		//
		// Only a selection is worth a note. The login fields and the email an
		// organization switch writes back as it read them are the token's own.
		if slices.Contains(environmentFields, field) || field == "last_used_workspace" {
			unsavedSelectionNote(cKey, field)
		}
		return nil
	}
	if s, ok := value.(string); ok && isLoginField(field) {
		putLoginField(cKey, field, s)
	} else {
		if writesEnvironmentField(cKey, field, value) {
			return nil
		}
		putContextField(cKey, field, value)
	}
	return saveConfig(viperHome, HomeConfigFile)
}

func shareContextField(cKey, field string, value interface{}) error {
	field = strings.ToLower(field)
	if !slices.Contains(loginFields, field) {
		return fmt.Errorf("%w: %s is not a login field", errNotLoginField, field)
	}
	for _, key := range append([]string{cKey}, contextKeysSharingLogin(cKey)...) {
		if s, ok := value.(string); ok && isLoginField(field) {
			putLoginField(key, field, s)
			continue
		}
		putContextField(key, field, value)
	}
	return saveConfig(viperHome, HomeConfigFile)
}

// putContextField updates one field in a context's map, in memory only. It
// intentionally reads the full context map, mutates the single field, and Sets
// the map back — rather than Set-ing the nested path directly — because viper's
// override layer doesn't merge with the file layer on nested Set. Subsequent
// UnmarshalKey calls on the parent key would otherwise return a partial struct
// with every unset field zeroed out.
// See https://github.com/spf13/viper/issues/1106.
//
// field must be lowercase: GetStringMap returns lowercase keys, and a second
// key that differs only in case collides with the first when viper folds them.
//
// Setting a token field marks the context's login as changed by this process,
// so the next write keeps it (see takeUnchangedLogins).
func putContextField(cKey, field string, value interface{}) {
	if isLoginField(field) {
		markLoginWrite(cKey)
	}
	storeContextField(cKey, field, value)
}

// storeContextField is putContextField without marking a login as changed.
func storeContextField(cKey, field string, value interface{}) {
	parentPath := fmt.Sprintf("%s.%s", contextsKey, cKey)
	ctxMap := viperHome.GetStringMap(parentPath)
	if ctxMap == nil {
		ctxMap = map[string]interface{}{}
	}
	ctxMap[field] = value
	viperHome.Set(parentPath, ctxMap)
}

// contextKeysSharingLogin returns the keys of the other contexts on cKey's
// identity provider tenant. A context that has not recorded its tenant shares
// with none.
func contextKeysSharingLogin(cKey string) []string {
	authDomain, authClientID := contextTenant(cKey)
	if authDomain == "" || authClientID == "" {
		return nil
	}
	var keys []string
	// AllSettings, not GetStringMap(contextsKey): viper answers that from the
	// highest layer that sets it, and a context this process has written
	// (viper.Set) hides every context it only read from the file.
	allContexts, _ := viperHome.AllSettings()[contextsKey].(map[string]interface{})
	for key := range allContexts {
		if strings.EqualFold(key, cKey) {
			continue
		}
		if d, id := contextTenant(key); d == authDomain && id == authClientID {
			keys = append(keys, key)
		}
	}
	return keys
}

func contextTenant(cKey string) (authDomain, authClientID string) {
	ctxMap := viperHome.GetStringMap(contextsKey + "." + cKey)
	authDomain, _ = ctxMap["auth_domain"].(string)
	authClientID, _ = ctxMap["auth_client_id"].(string)
	return authDomain, authClientID
}

// SetAPIHost records the host of this context's Astro API, which makes it an
// Astro context.
func (c *Context) SetAPIHost(host string) error {
	cKey, err := c.GetContextKey()
	if err != nil {
		return err
	}
	putContextField(cKey, "api_host", host)
	return saveConfig(viperHome, HomeConfigFile)
}

// SavedAPIHost is the Astro API host saved for domain, or "" when there is
// none: domain is astronomer.io, not an Astro domain, or not logged in to.
func SavedAPIHost(domain string) string {
	c := Context{Domain: domain}
	cKey, err := c.GetContextKey()
	if err != nil {
		return ""
	}
	return stringField(viperHome.GetStringMap(contextsKey+"."+cKey), "api_host")
}

// IsSavedAstroContext reports whether domain has a context an Astro login
// saved: one with the API host it found, or with an organization, which only
// an Astro login saves.
func IsSavedAstroContext(domain string) bool {
	c := Context{Domain: domain}
	cKey, err := c.GetContextKey()
	if err != nil {
		return false
	}
	saved := viperHome.GetStringMap(contextsKey + "." + cKey)
	return stringField(saved, "api_host") != "" || stringField(saved, "organization") != ""
}

// SavedAPIHosts are the Astro API hosts of the saved Astro contexts: the one
// astro login saved, else api.<domain> for one saved before hosts were.
func SavedAPIHosts() []string {
	var hosts []string
	contexts, _ := viperHome.AllSettings()[contextsKey].(map[string]interface{})
	for key := range contexts {
		saved := viperHome.GetStringMap(contextsKey + "." + key)
		host := stringField(saved, "api_host")
		if domain := stringField(saved, "domain"); host == "" && domain != "" && domain != domainutil.DefaultDomain && stringField(saved, "organization") != "" {
			host = "api." + domain
		}
		if host != "" {
			hosts = append(hosts, host)
		}
	}
	slices.Sort(hosts)
	return slices.Compact(hosts)
}

// APIHostFor is the host of domain's Astro API: the one login saved, else
// api.<domain>.
func APIHostFor(domain string) string {
	return cmp.Or(SavedAPIHost(domain), "api."+domain)
}

// SetAuthTenant records the identity provider tenant that issues this
// context's tokens: the domain and client ID from its host's auth config.
func (c *Context) SetAuthTenant(authDomain, authClientID string) error {
	cKey, err := c.GetContextKey()
	if err != nil {
		return err
	}
	if contextDomain, contextClientID := contextTenant(cKey); contextDomain == authDomain && contextClientID == authClientID {
		return nil
	}
	putContextField(cKey, "auth_domain", authDomain)
	putContextField(cKey, "auth_client_id", authClientID)
	return saveConfig(viperHome, HomeConfigFile)
}

// ContextsSharingLogin returns the contexts whose tokens come from the given
// identity provider tenant.
func ContextsSharingLogin(authDomain, authClientID string) ([]Context, error) {
	if authDomain == "" || authClientID == "" {
		return nil, nil
	}
	contexts, err := ListContexts()
	if err != nil {
		return nil, err
	}
	var sharing []Context
	for key := range contexts.Contexts {
		c := contexts.Contexts[key]
		if c.AuthDomain != authDomain || c.AuthClientID != authClientID {
			continue
		}
		// Configs written before SetContext stored a map[string]interface{}
		// often lack the domain field. The key still names it.
		if c.Domain == "" {
			c.Domain = strings.ReplaceAll(key, "_", ".")
		}
		ctxMap := viperHome.GetStringMap(contextsKey + "." + key)
		c.Token, c.RefreshToken = stringField(ctxMap, tokenField), stringField(ctxMap, refreshTokenField)
		resolveLogin(key, &c)
		sharing = append(sharing, c)
	}
	return sharing, nil
}

// set organization id and short name in context config
func (c *Context) SetOrganizationContext(orgID, orgProduct string) error {
	err := c.SetContextKey("organization", orgID) // c.Organization
	if err != nil {
		return err
	}

	err = c.SetContextKey("organization_product", orgProduct)
	if err != nil {
		return err
	}
	return nil
}

// SwitchContext sets the current config context to the one matching the provided Context struct
func (c *Context) SwitchContext() error {
	var err error
	ctx, err := c.GetContext()
	if err != nil {
		return err
	}

	viperHome.Set("context", ctx.Domain)
	err = saveConfig(viperHome, HomeConfigFile)
	if err != nil {
		return err
	}

	return nil
}

func (c *Context) DeleteContext() error {
	cKey, err := c.GetContextKey()
	if err != nil {
		return err
	}
	// Before any login the config has no contexts section at all, so there
	// is nothing to delete and nothing to assert a map type on.
	if !c.ContextExists() {
		return fmt.Errorf("%w: %s", ErrContextNotExist, c.Domain)
	}
	// Since viper does not have a way to unset or delete a key,
	// hence getting all contexts and delete the required context.
	// GetStringMap, not a type assertion on Get: it never returns nil.
	contexts := viperHome.GetStringMap(contextsKey)
	delete(contexts, cKey)
	viperHome.Set(contextsKey, contexts)
	err = saveConfig(viperHome, HomeConfigFile)
	if err != nil {
		return err
	}
	logins().Save(HomeConfigFile, cKey, secrets.Login{})
	return nil
}

func (c *Context) SetExpiresIn(value int64) error {
	cKey, err := c.GetContextKey()
	if err != nil {
		return err
	}
	expiretime := time.Now().Add(time.Duration(value) * time.Second)
	return setContextField(cKey, "ExpiresIn", expiretime)
}

func (c *Context) GetExpiresIn() (time.Time, error) {
	cKey, err := c.GetContextKey()
	if err != nil {
		return time.Time{}, err
	}

	// Only for the context read with the environment's token: one read
	// without it (ContextsSharingLogin) holds the saved login and its expiry.
	if l, ok := envLogin(cKey); ok && c.Token == l.token {
		return l.expiresAt, nil
	}
	cfgPath := fmt.Sprintf("%s.%s.%s", contextsKey, cKey, "ExpiresIn")
	return viperHome.GetTime(cfgPath), nil
}
