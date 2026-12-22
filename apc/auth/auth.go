package auth

import (
	httpContext "context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/docker/docker/api/types/versions"

	"github.com/astronomer/astro-cli/airflow"
	"github.com/astronomer/astro-cli/apc/workspace"
	"github.com/astronomer/astro-cli/config"
	"github.com/astronomer/astro-cli/context"
	"github.com/astronomer/astro-cli/houston"
	"github.com/astronomer/astro-cli/pkg/input"
	"github.com/astronomer/astro-cli/pkg/logger"
)

const (
	houstonOAuthRedirect     = "Please visit the following URL, authenticate and paste token in next prompt\n"
	inputOAuthToken          = "oAuth Token: " //nolint:gosec // false positive
	inputUsername            = "Username (leave blank for oAuth): "
	inputPassword            = "Password: "
	cliChooseWorkspace       = "Please choose a workspace:"
	cliSetWorkspaceExample   = "\nNo default workspace detected, you can list workspaces with \n\tastro workspace list\nand set your default workspace with \n\tastro workspace switch [WORKSPACEID]\n\n"
	houstonBasicAuthDisabled = "Basic authentication is disabled, conact administrator or defer back to oAuth"

	configSetDefaultWorkspace = "\n\"%s\" Workspace found. This is your default Workspace.\n"

	registryAuthSuccessMsg      = "\nSuccessfully authenticated to %s\n"
	defaultRegistryLoginFailMsg = "\nNot able to login to the private registry, please use `docker login %s` to manually login to the registry\n"
	registryAuthFailMsg         = "\nFailed to authenticate to the registry. Do you have Docker running?\nYou will not be able to push new images to your Airflow Deployment unless Docker is running.\nIf Docker is running and you are seeing this message, the registry is down or cannot be reached.\n"

	localhostDomain      = "localhost"
	houstonDomain        = "houston"
	localAPCDomain       = "localhost.me"
	registryDomainPrefix = "registry."
	defaultPageSize      = 100

	// Only tokens the auth proxy issues carry this prefix, never a Houston JWT or a service-account key.
	bffSessionTokenPrefix = "apcc_"
	bffLogoutPath         = "/bff/logout"
	bffLogoutWarningMsg   = "Warning: could not confirm the session ended on the server, so the token may stay valid until it expires: %s\n"
)

var (
	errOAuthDisabled = errors.New("cannot authenticate, oauth is disabled")
	errEmptyToken    = errors.New("--token-login was given no token")
	errNoToken       = errors.New("cannot authenticate: the login returned no token")

	// this is used to monkey patch the function in order to write unit test cases
	registryHandlerInit = airflow.RegistryHandlerInit

	bffLogoutTimeout = 5 * time.Second
)

// basicAuth handles authentication with the houston api
func basicAuth(username, password string, ctx *config.Context, client houston.ClientInterface) (string, error) {
	if password == "" {
		password, _ = input.Password(inputPassword)
	}

	return houston.Call(client.AuthenticateWithBasicAuth)(houston.BasicAuthRequest{Username: username, Password: password, Ctx: ctx})
}

var switchToLastUsedWorkspace = func(client houston.ClientInterface, c *config.Context) bool {
	if c.LastUsedWorkspace == "" {
		logger.Debug("last used workspace was empty")
		return false
	}

	// validate workspace
	workspace, err := client.ValidateWorkspaceID(c.LastUsedWorkspace)
	if err != nil || workspace != nil && workspace.ID != c.LastUsedWorkspace {
		logger.Debugf("last used workspace id is not valid: %s", err.Error())
		return false
	}

	if err := c.SetContextKey("workspace", workspace.ID); err != nil {
		logger.Debugf("unable to set workspace context: %s", err.Error())
		return false
	}

	return true
}

// oAuth handles oAuth with houston api
func oAuth(oAuthURL string) string {
	fmt.Printf("\n" + houstonOAuthRedirect + "\n")
	fmt.Println(oAuthURL + "\n")
	return input.Text(inputOAuthToken)
}

// RegistryAuth authenticates with the private registry.
// appConfigReq supplies optional workspace/deployment context for Houston 2.0+ appConfig; use zero value when unknown (e.g. login).
func RegistryAuth(client houston.ClientInterface, out io.Writer, registryDomain string, appConfigReq houston.GetAppConfigRequest) error {
	c, err := context.GetCurrentContext()
	if err != nil {
		return err
	}

	if c.Domain == localhostDomain || c.Domain == houstonDomain || c.Domain == localAPCDomain {
		return nil
	}

	appConfig, err := houston.Call(client.GetAppConfig)(appConfigReq)
	if err != nil {
		return err
	}

	// return early if version is >= 1.0.0 and no registry domain is supplied since we cannot proceed
	// the calling function should never supply a blank registry domain for versions >= 1.0.0
	if versions.GreaterThanOrEqualTo(appConfig.Version, "1.0.0") && !appConfig.Flags.BYORegistryEnabled && registryDomain == "" {
		return nil
	}

	var registry string
	switch {
	case appConfig.Flags.BYORegistryEnabled:
		// use the configured registry domain for BYO registry
		registry = appConfig.BYORegistryDomain
	case versions.GreaterThanOrEqualTo(appConfig.Version, "1.0.0"):
		// use the registry passed in for versions >= 1.0.0
		registry = registryDomain
	default:
		// default to registry.{domain} for versions < 1.0.0
		registry = registryDomainPrefix + c.Domain
	}

	// return the host portion of the registry, strip out any path info
	registryDomain, _, _ = strings.Cut(registry, "/")
	registryHandler, err := registryHandlerInit(registryDomain)
	if err != nil {
		return err
	}

	if !appConfig.Flags.BYORegistryEnabled {
		err = registryHandler.Login("user", c.Token)
	} else {
		err = registryHandler.Login("", "")
	}

	if err != nil && appConfig.Flags.BYORegistryEnabled {
		fmt.Fprintf(out, defaultRegistryLoginFailMsg, registryDomain)
		return nil
	}

	if err != nil {
		fmt.Fprint(out, registryAuthFailMsg)
		return err
	}

	fmt.Fprintf(out, registryAuthSuccessMsg, registry)
	return nil
}

func getWorkspaces(client houston.ClientInterface, interactive bool) ([]houston.Workspace, error) {
	var workspaces []houston.Workspace
	var err error

	if interactive {
		// To identify if the user has access to more than one workspace by setting workspace page size to 2, if so, take the user to the workspace switch flow.
		workspacePageSize := 2
		workspaces, err = houston.Call(client.PaginatedListWorkspaces)(houston.PaginatedListWorkspaceRequest{PageSize: workspacePageSize, PageNumber: 0})
	} else {
		workspaces, err = houston.Call(client.ListWorkspaces)(nil)
	}

	return workspaces, err
}

// Login handles authentication to houston and registry
func Login(domain string, oAuthOnly bool, username, password, token, houstonVersion string, client houston.ClientInterface, out io.Writer) error {
	var err error
	var pageSize int
	var interactive bool
	// not going for pagination if houston version is before 0.30.0, since that doesn't support pagination
	if houston.VerifyVersionMatch(houstonVersion, houston.VersionRestrictions{GTE: "0.30.0"}) {
		interactive = config.CFG.Interactive.GetBool()
		pageSize = config.CFG.PageSize.GetInt()
	}
	if !(pageSize > 0 && pageSize < defaultPageSize) {
		pageSize = defaultPageSize
	}

	ctx := &config.Context{Domain: domain}
	err = ctx.PrintSoftwareContext(out)
	if err != nil {
		return err
	}

	// A token given with --token-login has not been through Houston yet: it is
	// only known to work once a request made with it succeeds.
	given := token != ""
	token, err = resolveAuthToken(token, username, password, oAuthOnly, ctx, client)
	if err != nil {
		return err
	}

	// create cluster if no domain specified, else switch cluster
	err = checkClusterDomain(domain)
	if err != nil {
		return err
	}

	c, err := context.GetCurrentContext()
	if err != nil {
		return err
	}

	// The Houston client reads the token from the context, so it is saved
	// before the first request; previous is put back if a given token fails
	// it, so a mistyped or expired token does not replace a working login.
	previous := c.Token
	err = c.SetContextKey("token", token)
	if err != nil {
		return err
	}

	workspaces, err := getWorkspaces(client, interactive)
	if err != nil {
		if given {
			if restoreErr := c.SetContextKey("token", previous); restoreErr != nil {
				return errors.Join(err, restoreErr)
			}
		}
		return err
	}

	if len(workspaces) == 1 {
		w := workspaces[0]
		err = c.SetContextKey("workspace", w.ID)
		if err != nil {
			return err
		}
		// update last used workspace ID
		err = c.SetContextKey("last_used_workspace", w.ID)
		if err != nil {
			return err
		}
		fmt.Printf(configSetDefaultWorkspace, w.Label)
	}

	if len(workspaces) > 1 {
		// try to switch to last used workspace in cluster
		isSwitched := switchToLastUsedWorkspace(client, &c)

		if !isSwitched {
			// show switch menu with available workspace IDs
			fmt.Println("\n" + cliChooseWorkspace)

			if !interactive {
				pageSize = 0
			}
			err := workspace.Switch("", pageSize, client, out)
			if err != nil {
				fmt.Fprint(out, cliSetWorkspaceExample)
			}
		}
	}

	err = RegistryAuth(client, out, "", houston.GetAppConfigRequest{})
	if err != nil {
		logger.Debugf("There was an error logging into registry: %s", err.Error())
	}

	return nil
}

// Logout removes the locally stored token, resets the current context, and ends the session on the server when the token is one the auth proxy issued
func Logout(domain string, out io.Writer) {
	c, err := context.GetContext(domain)
	if err != nil {
		return
	}

	token := c.Token

	err = c.SetContextKey("token", "")
	if err != nil {
		fmt.Fprintln(out, "Failed to clear token: ", err.Error())
	} else {
		// remove the current context
		err = config.ResetCurrentContext()
		if err != nil {
			fmt.Fprintln(out, "Failed to reset current context: ", err.Error())
		}
	}

	if strings.HasPrefix(token, bffSessionTokenPrefix) {
		if err := revokeBFFSession(&c, token); err != nil {
			fmt.Fprintf(out, bffLogoutWarningMsg, err.Error())
		}
	}
}

// revokeBFFSession asks the auth proxy on the context's Houston host to end every session on the token's login
func revokeBFFSession(c *config.Context, token string) error {
	logoutURL, err := url.Parse(c.GetSoftwareAPIURL())
	if err != nil {
		return err
	}
	logoutURL.Path = bffLogoutPath

	ctx, cancel := httpContext.WithTimeout(httpContext.Background(), bffLogoutTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, logoutURL.String(), http.NoBody)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)

	client := houston.NewHTTPClient().HTTPClient
	// A redirect to another host drops Authorization, and the auth proxy answers 204 even with no token, so a followed redirect could pass as a logout.
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("auth proxy logout returned status %d", resp.StatusCode)
	}
	return nil
}

func checkClusterDomain(domain string) error {
	// If no domain specified
	// Create cluster if it does not exist
	if domain != "" {
		if !context.Exists(domain) {
			// Save new context since it did not exists
			err := context.SetContext(domain)
			if err != nil {
				return err
			}
		}

		// Switch context now that we ensured context exists
		err := context.Switch(domain)
		if err != nil {
			return err
		}
	}
	return nil
}

// resolveAuthToken returns the provided token when non-empty, without the
// whitespace a script reading it from a file leaves and without a "Bearer "
// the Houston client adds itself; otherwise it runs the interactive
// basic-auth/oAuth flow against Houston to obtain one. It never returns an
// empty token without an error: Login would save it over the login there is.
func resolveAuthToken(token, username, password string, oAuthOnly bool, ctx *config.Context, client houston.ClientInterface) (string, error) {
	if token != "" {
		token = strings.TrimSpace(token)
		if scheme, rest, ok := strings.Cut(token, " "); ok && strings.EqualFold(scheme, "Bearer") {
			token = strings.TrimSpace(rest)
		} else if strings.EqualFold(token, "Bearer") {
			// The scheme alone names no token.
			token = ""
		}
		if token == "" {
			return "", errEmptyToken
		}
		return token, nil
	}
	authConfig, err := houston.Call(client.GetAuthConfig)(ctx)
	if err != nil {
		return "", err
	}
	if username == "" && !oAuthOnly && authConfig.LocalEnabled {
		username = input.Text(inputUsername)
	}
	token, err = getAuthToken(username, password, authConfig, ctx, client)
	if err != nil {
		return "", err
	}
	if token == "" {
		return "", errNoToken
	}
	return token, nil
}

func getAuthToken(username, password string, authConfig *houston.AuthConfig, ctx *config.Context, client houston.ClientInterface) (string, error) {
	var token string
	var err error
	if username == "" {
		if len(authConfig.AuthProviders) > 0 {
			token = oAuth(ctx.GetSoftwareAppURL() + "/token")
		} else {
			return "", errOAuthDisabled
		}
	} else {
		if authConfig.LocalEnabled {
			token, err = basicAuth(username, password, ctx, client)
			if err != nil {
				return "", fmt.Errorf("local auth login failed: %w", err)
			}
		} else {
			fmt.Println(houstonBasicAuthDisabled)
		}
	}
	return token, nil
}
