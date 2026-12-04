package auth

import (
	http_context "context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/pkg/browser"
	"github.com/pkg/errors"

	"github.com/astronomer/astro-cli/astro-client-v1"
	"github.com/astronomer/astro-cli/cloud/workspace"
	"github.com/astronomer/astro-cli/config"
	"github.com/astronomer/astro-cli/context"
	"github.com/astronomer/astro-cli/pkg/ansi"
	"github.com/astronomer/astro-cli/pkg/astroauth"
	"github.com/astronomer/astro-cli/pkg/domainutil"
	"github.com/astronomer/astro-cli/pkg/httputil"
	"github.com/astronomer/astro-cli/pkg/logger"
	"github.com/astronomer/astro-cli/pkg/util"
)

const (
	cliChooseWorkspace     = "Please choose a workspace:"
	cliSetWorkspaceExample = "\nNo default workspace detected, you can list workspaces with \n\tastro workspace list\nand set your default workspace with \n\tastro workspace switch [WORKSPACEID]\n\n"

	configSetDefaultWorkspace = "\"%s\" Workspace found. This is your default Workspace.\n"

	registryAuthSuccessMsg = "Successfully authenticated to Astronomer"
)

var (
	httpClient          = httputil.NewHTTPClient()
	openURL             = browser.OpenURL
	ErrorNoOrganization = errors.New("no organization found. Please contact your Astro Organization Owner to be invited to the organization")
	errEmailNotFound    = errors.New("cannot retrieve email")
)

var (
	err             error
	callbackChannel = make(chan CallbackMessage, 1)
	callbackTimeout = time.Second * 300
	redirectURI     = "http://localhost:12345/callback"
	callbackServer  = "localhost:12345"
)

var authenticator = Authenticator{
	userInfoRequester: requestUserInfo,
	tokenRequester:    requestToken,
	callbackHandler:   authorizeCallbackHandler,
}

// Config is an alias for astroauth.AuthConfig.
type Config = astroauth.AuthConfig

func requestUserInfo(authConfig Config, accessToken string) (UserInfo, error) {
	addr := authConfig.DomainURL + "userinfo"
	ctx := http_context.Background()
	doOptions := &httputil.DoOptions{
		Context: ctx,
		Headers: map[string]string{"Content-Type": "application/json", "Authorization": fmt.Sprintf("Bearer %s", accessToken)},
		Path:    addr,
		Method:  http.MethodGet,
	}
	res, err := httpClient.Do(doOptions)
	if err != nil {
		return UserInfo{}, fmt.Errorf("cannot retrieve userinfo: %w", err)
	}
	defer res.Body.Close()

	var user UserInfo
	err = json.NewDecoder(res.Body).Decode(&user)
	if err != nil {
		return UserInfo{}, fmt.Errorf("cannot decode userinfo response: %w", err)
	}
	if user.Email == "" {
		return UserInfo{}, errEmailNotFound
	}
	return user, nil
}

// request a device code from auth0 for the user's cli
// Get user's token using PKCE flow
func requestToken(authConfig Config, verifier, code string) (Result, error) {
	addr := authConfig.DomainURL + "oauth/token"
	data := url.Values{
		"client_id":     {authConfig.ClientID},
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"code_verifier": {verifier},
		"redirect_uri":  {redirectURI},
	}
	ctx := http_context.Background()
	doOptions := &httputil.DoOptions{
		Data:    []byte(data.Encode()),
		Context: ctx,
		Headers: map[string]string{"Content-Type": "application/x-www-form-urlencoded"},
		Path:    addr,
		Method:  http.MethodPost,
	}
	res, err := httpClient.Do(doOptions)
	if err != nil {
		return Result{}, fmt.Errorf("cannot retrieve token: %w", err)
	}
	defer res.Body.Close()

	var tokenRes postTokenResponse
	err = json.NewDecoder(res.Body).Decode(&tokenRes)
	if err != nil {
		return Result{}, fmt.Errorf("cannot decode response: %w", err)
	}

	if tokenRes.Error != nil {
		return Result{}, errors.New(tokenRes.ErrorDescription)
	}
	return Result{
		RefreshToken: tokenRes.RefreshToken,
		AccessToken:  tokenRes.AccessToken,
		ExpiresIn:    tokenRes.ExpiresIn,
	}, nil
}

func authorizeCallbackHandler() (string, error) {
	m := http.NewServeMux()
	s := http.Server{Addr: callbackServer, Handler: m, ReadHeaderTimeout: 0}
	m.HandleFunc("/callback", func(w http.ResponseWriter, req *http.Request) {
		defer req.Body.Close()
		if errorCode, ok := req.URL.Query()["error"]; ok {
			callbackChannel <- CallbackMessage{errorMessage: fmt.Sprintf("Could not authorize your device. %s: %s",
				errorCode, req.URL.Query()["error_description"])}
			resp := &http.Request{}
			http.Redirect(w, resp, "https://auth.astronomer.io/device/denied", http.StatusFound)
		} else {
			callbackChannel <- CallbackMessage{authorizationCode: req.URL.Query().Get("code")}
			resp := &http.Request{}
			http.Redirect(w, resp, "https://auth.astronomer.io/device/success", http.StatusFound)
		}
	})
	go func() {
		if err := s.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Fatal(err)
		}
	}()

	// Wait for code on channel, or timeout
	authorizationCode := ""
	for authorizationCode == "" {
		select {
		case callbackMessage := <-callbackChannel:
			if callbackMessage.errorMessage != "" {
				return "", errors.New(callbackMessage.errorMessage)
			}
			authorizationCode = callbackMessage.authorizationCode
		case <-time.After(callbackTimeout):
			err := s.Shutdown(http_context.Background())
			if err != nil {
				fmt.Printf("error: %s", err)
			}
			return "", errors.New("the operation has timed out")
		}
	}
	err := s.Shutdown(http_context.Background())
	if err != nil {
		fmt.Printf("error: %s", err)
	}

	// return code
	return authorizationCode, nil
}

func (a *Authenticator) authDeviceLogin(authConfig Config, shouldDisplayLoginLink bool) (Result, error) { //nolint:gocritic
	// Generate PKCE verifier and challenge
	token := make([]byte, 32)                            //nolint:mnd
	r := rand.New(rand.NewSource(time.Now().UnixNano())) //nolint:gosec
	r.Read(token)
	verifier := util.Base64URLEncode(token)
	hash32 := sha256.Sum256([]byte(verifier)) // Sum256 returns a [32]byte
	hash := hash32[:]
	challenge := util.Base64URLEncode(hash)
	spinnerMessage := "Waiting for login to complete in browser"
	var res Result

	authorizeURL := fmt.Sprintf(
		"%sauthorize?prompt=login&audience=%s&client_id=%s&redirect_uri=%s&scope=openid profile email offline_access&response_type=code&response_mode=query&code_challenge=%s&code_challenge_method=S256",
		authConfig.DomainURL,
		authConfig.Audience,
		authConfig.ClientID,
		redirectURI,
		challenge,
	)

	authorizeURL = strings.Replace(authorizeURL, " ", "%20", -1)

	// open browser
	if !shouldDisplayLoginLink {
		fmt.Printf("%s to open the browser to log in or %s to quit…", ansi.Green("Press Enter"), ansi.Red("^C"))
		_, err := fmt.Scanln()
		if err != nil {
			return Result{}, err
		}
		err = openURL(authorizeURL)
		if err != nil {
			fmt.Println("\nUnable to open the URL, please visit the following link: " + authorizeURL)
			fmt.Printf("\n")
		}
		err = ansi.Spinner(spinnerMessage, func() error {
			authorizationCode, err := a.callbackHandler()
			if err != nil {
				return err
			}
			res, err = a.tokenRequester(authConfig, verifier, authorizationCode)
			return err
		})
		if err != nil {
			return Result{}, err
		}
	} else {
		fmt.Println("Please visit the following link on a device with a browser: " + authorizeURL)
		authorizationCode, err := a.callbackHandler()
		if err != nil {
			return Result{}, err
		}
		res, err = a.tokenRequester(authConfig, verifier, authorizationCode)
		if err != nil {
			return Result{}, err
		}
	}

	return res, nil
}

// resolveActiveOrg returns the org the current context points at. When a context
// org is set, we fetch it directly by ID — listing-and-searching with no limit
// silently fell back to the first page's [0] when the user belonged to more orgs
// than the API's default page size (#2083).
//
// If GetOrganization returns 403/404, the context org is no longer accessible
// (membership revoked, org deleted, or state left over from a prior account on
// the same domain), so we fall through to list-and-pick-first to keep the user
// usable. Properly scrubbing identity-scoped state on logout and hydrating it
// on login would let us drop that fallback — see #2097.
func resolveActiveOrg(c *config.Context, astroV1Client astrov1.APIClient) (*astrov1.Organization, error) {
	if c.Organization != "" {
		orgResp, err := astroV1Client.GetOrganizationWithResponse(http_context.Background(), c.Organization, &astrov1.GetOrganizationParams{})
		if err != nil {
			return nil, err
		}
		stale := orgResp.HTTPResponse != nil && (orgResp.HTTPResponse.StatusCode == http.StatusForbidden || orgResp.HTTPResponse.StatusCode == http.StatusNotFound)
		if !stale {
			if err := astrov1.NormalizeAPIError(orgResp.HTTPResponse, orgResp.Body); err != nil {
				return nil, err
			}
			if orgResp.JSON200 == nil {
				return nil, ErrorNoOrganization
			}
			return orgResp.JSON200, nil
		}
	}

	limit := 100
	orgsResp, err := astroV1Client.ListOrganizationsWithResponse(http_context.Background(), &astrov1.ListOrganizationsParams{Limit: &limit})
	if err != nil {
		return nil, err
	}
	if err := astrov1.NormalizeAPIError(orgsResp.HTTPResponse, orgsResp.Body); err != nil {
		return nil, err
	}
	orgs := orgsResp.JSON200.Organizations
	if len(orgs) == 0 {
		return nil, ErrorNoOrganization
	}
	return &orgs[0], nil
}

func switchToLastUsedWorkspace(c *config.Context, workspaces []astrov1.Workspace) (astrov1.Workspace, bool, error) {
	if c.LastUsedWorkspace != "" {
		for i := range workspaces {
			if c.LastUsedWorkspace == workspaces[i].Id {
				err := c.SetContextKey("workspace", workspaces[i].Id)
				if err != nil {
					return astrov1.Workspace{}, false, err
				}
				return workspaces[i], true, nil
			}
		}
	}
	return astrov1.Workspace{}, false, nil
}

// check client status after a successfully login
func CheckUserSession(c *config.Context, astroV1Client astrov1.APIClient, out io.Writer) error {
	// fetch self user based on token
	// we set CreateIfNotExist to true so we always create astro user when a successfully login
	createIfNotExist := true
	selfResp, err := astroV1Client.GetSelfUserWithResponse(http_context.Background(), &astrov1.GetSelfUserParams{
		CreateIfNotExist: &createIfNotExist,
	})
	if err != nil {
		return err
	}
	err = astrov1.NormalizeAPIError(selfResp.HTTPResponse, selfResp.Body)
	if err != nil {
		return err
	}
	activeOrg, err := resolveActiveOrg(c, astroV1Client)
	if err != nil {
		return err
	}

	orgProduct := "HYBRID"
	if activeOrg.Product != nil {
		orgProduct = fmt.Sprintf("%s", *activeOrg.Product) //nolint
	}
	err = c.SetOrganizationContext(activeOrg.Id, orgProduct)
	if err != nil {
		return err
	}
	workspaces, err := workspace.GetWorkspaces(astroV1Client)
	if err != nil {
		return err
	}
	if len(workspaces) == 1 {
		w := workspaces[0]
		err = c.SetContextKey("workspace", w.Id)
		if err != nil {
			return err
		}
		// update last used workspace ID
		err = c.SetContextKey("last_used_workspace", w.Id)
		if err != nil {
			return err
		}
		fmt.Printf(configSetDefaultWorkspace, w.Name)
	}
	if len(workspaces) > 1 {
		// try to switch to last used workspace in context
		w, isSwitched, err := switchToLastUsedWorkspace(c, workspaces)
		if err != nil {
			return err
		}
		if !isSwitched {
			// show switch menu with available workspace IDs
			fmt.Println("\n" + cliChooseWorkspace)
			err := workspace.Switch("", astroV1Client, out)
			if err != nil {
				fmt.Print(cliSetWorkspaceExample)
			}
		} else {
			fmt.Printf(configSetDefaultWorkspace, w.Name)
		}
	}
	return nil
}

// Login handles authentication to astronomer api and registry
func Login(domain, token string, astroV1Client astrov1.APIClient, out io.Writer, shouldDisplayLoginLink bool) error {
	var res Result
	domain = domainutil.FormatDomain(domain)
	authConfig, err := FetchDomainAuthConfig(domain)
	if err != nil {
		return err
	}
	// Welcome User
	fmt.Print("Welcome to the Astro CLI 🚀\n")
	fmt.Print("To learn more about Astro, go to https://www.astronomer.io/docs\n")

	c, _ := context.GetCurrentContext()

	if token == "" {
		res, err = authenticator.authDeviceLogin(authConfig, shouldDisplayLoginLink)
		if err != nil {
			return err
		}
	} else {
		fmt.Print("You are logging into Astro via an OAuth token\nThis token will expire in 1 hour and will not refresh\n")
		res = Result{
			AccessToken: token,
			ExpiresIn:   3600, //nolint:mnd
		}
	}

	// fetch user info base on access token
	userInfo, err := authenticator.userInfoRequester(authConfig, res.AccessToken)
	if err != nil {
		return err
	}
	// set email base on userinfo so it always match with access token
	res.UserEmail = userInfo.Email

	// Create context if it does not exist
	if domain != "" {
		// Switch context now that we ensured context exists
		err = context.Switch(domain)
		if err != nil {
			return err
		}
	}
	c, err = context.GetCurrentContext()
	if err != nil {
		return err
	}

	err = res.writeToContext(&c)
	if err != nil {
		return err
	}

	fmt.Printf("Logging in as %s\n", ansi.Green(res.UserEmail))

	err = CheckUserSession(&c, astroV1Client, out)
	if err != nil {
		return err
	}

	fmt.Println(registryAuthSuccessMsg)
	return nil
}

// Logout logs a user out of an Astro domain. It clears every credential held in
// the domain's context (access token, refresh token, email and expiry) so no
// live token is left behind in the config file, and unsets the current context
// when that domain was the current one.
func Logout(domain string, out io.Writer) error {
	// Login stores cloud.astronomer.io under astronomer.io, so look it up the same way
	given := domain
	domain = domainutil.FormatDomain(domain)
	c, err := context.GetContext(domain)
	if err != nil {
		return fmt.Errorf("failed to find a login for %s: %w", given, err)
	}

	if err := c.ClearCredentials(); err != nil {
		return fmt.Errorf("failed to clear the credentials for %s: %w", domain, err)
	}

	// Logging out of another domain leaves the current one selected
	if current, err := config.GetCurrentDomain(); err == nil && current == domain {
		if err := config.ResetCurrentContext(); err != nil {
			return fmt.Errorf("failed to reset the current context: %w", err)
		}
	}

	fmt.Fprintln(out, "Successfully logged out of Astronomer")
	return nil
}

// detectTimeout bounds each request DetectAPIHost makes, so a domain whose
// candidate hosts never answer (an APC install behind a firewall) costs its
// login a few seconds at most.
const detectTimeout = 5 * time.Second

// DetectAPIHost finds the host of the Astro API that serves domain, for a
// domain other than astronomer.io: the first of domainutil.APIHostCandidates
// that answers the login configuration request with a configuration. No
// token is sent. false means none did, and domain is not an Astro domain.
func DetectAPIHost(domain string) (string, bool) {
	for _, host := range domainutil.APIHostCandidates(domain) {
		ctx, cancel := http_context.WithTimeout(http_context.Background(), detectTimeout)
		res, err := httpClient.Do(&httputil.DoOptions{
			Context: ctx,
			Headers: map[string]string{"X-Astro-Client-Identifier": "cli"},
			Path:    domainutil.URLOnHost("https", host, astroauth.AuthConfigEndpoint),
			Method:  http.MethodGet,
		})
		if err != nil {
			cancel()
			continue
		}
		var c Config
		ok := res.StatusCode == http.StatusOK && json.NewDecoder(res.Body).Decode(&c) == nil && c.ClientID != "" && c.DomainURL != ""
		res.Body.Close()
		cancel()
		if ok {
			return host, true
		}
	}
	return "", false
}

func FetchDomainAuthConfig(domain string) (Config, error) {
	if !context.IsCloudDomain(domain) {
		return Config{}, errors.New("Error! Invalid domain. You are attempting to login into Astro. " +
			"Are you trying to authenticate to APC? If so, please change your current context with 'astro context switch'")
	}

	addr := domainutil.URLOnHost("https", config.APIHostFor(domain), astroauth.AuthConfigEndpoint)

	ctx := http_context.Background()
	doOptions := &httputil.DoOptions{
		Context: ctx,
		Headers: map[string]string{
			"Content-Type":              "application/json",
			"X-Astro-Client-Identifier": "cli",
		},
		Path:   addr,
		Method: http.MethodGet,
	}
	res, err := httpClient.Do(doOptions)
	if err != nil {
		return Config{}, err
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		return Config{}, errors.New("something went wrong! Try again or contact Astronomer Support")
	}

	var authConfig Config
	err = json.NewDecoder(res.Body).Decode(&authConfig)
	if err != nil {
		return Config{}, fmt.Errorf("cannot decode response: %w", err)
	}

	return authConfig, nil
}
