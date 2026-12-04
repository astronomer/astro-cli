package auth

import (
	"cmp"
	http_context "context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/pkg/browser"
	"github.com/pkg/errors"

	"github.com/astronomer/astro-cli/config"
	"github.com/astronomer/astro-cli/context"
	"github.com/astronomer/astro-cli/internal/platform/astro/clients/astrov1"
	"github.com/astronomer/astro-cli/internal/platform/astro/workspace"
	"github.com/astronomer/astro-cli/pkg/ansi"
	"github.com/astronomer/astro-cli/pkg/astroauth"
	"github.com/astronomer/astro-cli/pkg/domainutil"
	"github.com/astronomer/astro-cli/pkg/httputil"
	"github.com/astronomer/astro-cli/pkg/input"
)

const (
	cliChooseWorkspace     = "Choose a Workspace:"
	cliSetWorkspaceExample = "\nNo default Workspace set. List Workspaces with\n\tastro workspace list\nand set the default with\n\tastro workspace switch [WORKSPACEID]\n\n"

	configSetDefaultWorkspace = "Default Workspace is %q\n"

	registryAuthSuccessMsg = "Authenticated to Astronomer"

	// AccessTokenRefreshMargin is how close to its expiry an access token is
	// refreshed rather than used.
	AccessTokenRefreshMargin = 5 * time.Minute
)

var (
	httpClient          = httputil.NewHTTPClient()
	openURL             = browser.OpenURL
	refreshAccessToken  = astroauth.RefreshToken
	exitOnInterrupt     = os.Exit
	ErrorNoOrganization = errors.New("no Organization found; ask an Astro Organization Owner to invite you")
	errEmailNotFound    = errors.New("cannot retrieve email")

	// ErrEmailVerificationPending reports a sign-up that worked but left the
	// email address unverified. The identity provider denies the authorization
	// with access_denied and puts the real message in error_description, so the
	// description is the only thing that tells this apart from a real refusal.
	ErrEmailVerificationPending = errors.New("your account is created but your email address is not verified yet")

	// ErrLoginNeeded reports a run that needed a browser login and may not
	// start one, such as any command under --output json. It is not an
	// input.RequiredError: no flag answers it, and a script branches on it as
	// unauthenticated, the same as an expired session.
	ErrLoginNeeded = errors.New("this command needs you to log in")
)

// The length the generated organization name is held to: a shorter one gets a
// suffix, a longer one is cut.
const (
	minOrgNameLen = 3
	maxOrgNameLen = 50
)

// orgNameForbidden matches every run of characters an organization name cannot
// hold, so bootstrapOrganization can replace each run with a single dash.
var orgNameForbidden = regexp.MustCompile(`[^a-zA-Z0-9-]+`)

// signupVerificationPattern matches the denial the identity provider returns
// while an email address is unverified, for example "Thanks for signing up.
// Please check your inbox for a verification email to get started."
var signupVerificationPattern = regexp.MustCompile(`(?i)verif\w*\s+(your\s+)?email`)

var (
	callbackTimeout = time.Second * 300
	// callbackShutdownTimeout bounds how long a finished login waits for the callback server to drain.
	// By then the browser has its redirect, so what is left is an idle connection, such as a
	// browser's preconnect, and a short wait is enough.
	callbackShutdownTimeout = time.Second
	redirectURI             = "http://localhost:12345/callback"
	callbackServer          = "localhost:12345"
	// callbackListening is called with the bound address once the callback
	// listener is open. Tests use it to learn the port of a localhost:0 bind.
	callbackListening = func(net.Addr) {}
)

var authenticator = Authenticator{
	userInfoRequester: requestUserInfo,
	tokenRequester:    requestToken,
	callbackHandler:   authorizeCallbackHandlerTo(ansi.Messages),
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

// authorizeError turns the identity provider's error query parameters into an
// error. A denial that names an unverified email address is a sign-up that
// worked, so it gets its own error and the caller can say so.
func authorizeError(errorCode, errorDescription []string) error {
	if slices.Contains(errorCode, "access_denied") && signupVerificationPattern.MatchString(strings.Join(errorDescription, " ")) {
		return ErrEmailVerificationPending
	}
	return fmt.Errorf("could not authorize your device: %s: %s", errorCode, errorDescription)
}

// authorizeCallbackHandlerTo is the login callback that waits for the
// browser's authorization code, with its warnings (a callback server that
// would not shut down) going to errOut.
func authorizeCallbackHandlerTo(errOut io.Writer) AuthorizeCallbackHandler {
	return func(state string) (string, error) { return authorizeCallback(errOut, state) }
}

// loginStateBytes is how much randomness a login's OAuth state carries, as
// much as its PKCE verifier.
const loginStateBytes = 32

// newLoginState is a login's OAuth state: random, sent with the authorize
// request and returned by the identity provider on its redirect to the
// callback, success or error alike, so the callback can tell that redirect
// from any other request that reaches it.
func newLoginState() (string, error) {
	b := make([]byte, loginStateBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("cannot generate the login state: %w", err)
	}
	return astroauth.Base64URLEncode(b), nil
}

// callbackMux serves the login callback. The first result goes to results and
// later ones (a refresh, a retry) are dropped, so a repeated hit never blocks
// the handler and still gets the normal redirect page. A hit that carries
// neither a code nor an error (a prefetch, a probe, a manual visit) is not a
// result: it must not take the slot the real one needs, and it must not be
// told the login succeeded.
//
// Nor is one whose state is not this login's: only the identity provider's
// redirect carries it. Any page the browser loads can request the callback,
// and without the check a ?error= from one ended the login waiting for the
// real answer. It is refused and left out, and the login goes on waiting.
func callbackMux(results chan<- CallbackMessage, state string) *http.ServeMux {
	send := func(msg CallbackMessage) {
		select {
		case results <- msg:
		default:
		}
	}
	m := http.NewServeMux()
	m.HandleFunc("/callback", func(w http.ResponseWriter, req *http.Request) {
		defer req.Body.Close()
		if _, hasError := req.URL.Query()["error"]; !hasError && req.URL.Query().Get("code") == "" {
			http.Error(w, "No authorization code was received. Return to the terminal and sign in again.", http.StatusBadRequest)
			return
		}
		if subtle.ConstantTimeCompare([]byte(req.URL.Query().Get("state")), []byte(state)) != 1 {
			http.Error(w, "This sign-in belongs to a different login attempt, such as an earlier astro login. Finish signing in from the link the terminal printed most recently.", http.StatusBadRequest)
			return
		}
		if errorCode, ok := req.URL.Query()["error"]; ok {
			send(CallbackMessage{err: authorizeError(errorCode, req.URL.Query()["error_description"])})
			resp := &http.Request{}
			http.Redirect(w, resp, "https://auth.astronomer.io/device/denied", http.StatusFound)
		} else {
			send(CallbackMessage{authorizationCode: req.URL.Query().Get("code")})
			resp := &http.Request{}
			http.Redirect(w, resp, "https://auth.astronomer.io/device/success", http.StatusFound)
		}
	})
	return m
}

func authorizeCallback(errOut io.Writer, state string) (string, error) {
	// One channel per login, so a result left over from an earlier attempt
	// can't answer this one.
	results := make(chan CallbackMessage, 1)
	fresh := &freshConns{conns: map[net.Conn]struct{}{}}
	s := http.Server{Handler: callbackMux(results, state), ReadHeaderTimeout: 0, ConnState: fresh.track}
	// Shutdown counts a connection that has sent nothing yet, such as a
	// browser's preconnect, as busy for several seconds. Drop those once the
	// listener is closed (so no new one can slip in) rather than wait on them.
	s.RegisterOnShutdown(fresh.closeAll)
	// Bind before serving, so an address already taken reaches the caller as an
	// error rather than ending the process from inside the goroutine below.
	listener, err := net.Listen("tcp", callbackServer)
	if err != nil {
		return "", fmt.Errorf("cannot open the login callback on %s: %w. Close any other astro login and try again", callbackServer, err)
	}
	callbackListening(listener.Addr())
	go func() {
		if err := s.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			// The caller selects on this channel, so it hears a server that
			// stops early instead of waiting out the callback timeout.
			select {
			case results <- CallbackMessage{err: fmt.Errorf("the login callback server stopped: %w", err)}:
			default:
			}
		}
	}()

	// Every way out of the wait below, the error a browser reports included,
	// must release the port, or the next login in this process can't bind it.
	defer func() {
		// A stuck connection must not keep a finished login from returning.
		ctx, cancel := http_context.WithTimeout(http_context.Background(), callbackShutdownTimeout)
		defer cancel()
		if err := s.Shutdown(ctx); err != nil {
			// Hitting the bound means something is still open after the result
			// was chosen: an idle connection, a handler stalled past the bound
			// or a slow header read. Force-closing it is the normal way to
			// finish, and the login has already succeeded, so say nothing
			// unless the close fails too.
			closeErr := s.Close()
			if closeErr != nil || !errors.Is(err, http_context.DeadlineExceeded) {
				ansi.Warn(errOut, fmt.Sprintf("could not shut down the login callback server: %s", shutdownFailure(err, closeErr)))
			}
		}
	}()

	// Wait for the result, or time out
	select {
	case callbackMessage := <-results:
		if callbackMessage.err != nil {
			return "", callbackMessage.err
		}
		return callbackMessage.authorizationCode, nil
	case <-time.After(callbackTimeout):
		return "", errors.New("the login timed out")
	}
}

// freshConns tracks the connections that have been accepted but have not yet
// started a request.
type freshConns struct {
	mu    sync.Mutex
	conns map[net.Conn]struct{}
}

func (f *freshConns) track(c net.Conn, state http.ConnState) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if state == http.StateNew {
		f.conns[c] = struct{}{}
		return
	}
	delete(f.conns, c)
}

func (f *freshConns) closeAll() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for c := range f.conns {
		c.Close() //nolint:errcheck // the connection never sent a request
		delete(f.conns, c)
	}
}

// shutdownFailure describes a callback server that would not shut down, and
// would not close either when closeErr is set.
func shutdownFailure(shutdownErr, closeErr error) error {
	if closeErr == nil {
		return shutdownErr
	}
	return fmt.Errorf("%w; closing it failed too: %v", shutdownErr, closeErr)
}

// quitOnInterrupt ends the process on ^C or SIGTERM while a login waits on the
// user. main turns the first signal into a context cancel, and neither the
// Enter prompt nor the callback server can see that context, so without this
// the first ^C is swallowed and the login waits out its five-minute timeout.
func quitOnInterrupt() (stop func()) {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		select {
		case <-signals:
			fmt.Fprintln(os.Stderr)
			exitOnInterrupt(130) //nolint:mnd // the shell's exit status for a process ended by SIGINT
		case <-done:
		}
	}()
	return func() {
		signal.Stop(signals)
		close(done)
	}
}

func (a *Authenticator) authDeviceLogin(authConfig Config, shouldDisplayLoginLink, signup, force bool) (Result, error) {
	verifier, challenge, err := astroauth.GeneratePKCE()
	if err != nil {
		return Result{}, err
	}
	state, err := newLoginState()
	if err != nil {
		return Result{}, err
	}
	spinnerMessage := "Waiting for login to complete in browser"
	var res Result

	authorizeURL := fmt.Sprintf(
		"%sauthorize?audience=%s&client_id=%s&redirect_uri=%s&scope=openid profile email offline_access&response_type=code&response_mode=query&code_challenge=%s&code_challenge_method=S256",
		authConfig.DomainURL,
		authConfig.Audience,
		authConfig.ClientID,
		redirectURI,
		challenge,
	)

	authorizeURL = strings.Replace(authorizeURL, " ", "%20", -1)
	// base64url, so it needs no escaping.
	authorizeURL += "&state=" + state

	if force || signup {
		authorizeURL += "&prompt=login"
	}
	if signup {
		// screen_hint routes the universal login to its sign-up screen;
		// ext-signup-source tags the account the way the web flow's
		// ext-* params do, so the funnel can tell CLI signups apart.
		authorizeURL += "&screen_hint=signup&ext-signup-source=cli"
	}

	stopWatching := quitOnInterrupt()
	defer stopWatching()

	// A run that may not open a browser (CI, --non-interactive, no terminal on
	// stdin or stderr: a coding agent's shell, `astro login </dev/null`; or an
	// SSH session) never answers the Press Enter gate below, so it takes the
	// login-link path: it prints the link and waits for the browser's callback
	// instead of blocking on stdin.
	if !shouldDisplayLoginLink && input.CanOpenBrowser() {
		action := "log in"
		if signup {
			action = "create your Astro account"
			fmt.Fprintf(os.Stderr, "Already have an Astro account? Log in from the same page, or run %s.\n", ansi.ForStderr().Cyan("astro login --signin"))
		}
		fmt.Fprintf(os.Stderr, "%s to open the browser to %s or %s to quit…", ansi.ForStderr().Green("Press Enter"), action, ansi.ForStderr().Red("^C"))
		_, err := fmt.Scanln()
		if err != nil {
			return Result{}, err
		}
		err = openURL(authorizeURL)
		if err != nil {
			fmt.Fprintln(os.Stderr, "\nCould not open the browser. Open this link: "+authorizeURL)
			fmt.Fprintln(os.Stderr)
		}
		err = ansi.Spinner(spinnerMessage, func() error {
			authorizationCode, err := a.callbackHandler(state)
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
		fmt.Fprintln(os.Stderr, "Open this link on a device with a browser: "+authorizeURL)
		authorizationCode, err := a.callbackHandler(state)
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

// askToCreateOrganization asks a login with no organization whether to create
// one. A read error answers no, same as declining; a run that may not ask, or
// one interrupted, is refused instead, since that is neither answer.
func askToCreateOrganization() (bool, error) {
	create, err := input.Confirm("No Organization found. Create a free Organization now", input.AnsweredBy("--signup to astro login"))
	if input.IsRequired(err) {
		// Nobody could answer. The answer is not a flag of this login: the
		// account needs an organization, which it gets in the Astro UI or from
		// an invitation.
		return false, input.Required(errors.New("this account has no Organization and this run cannot ask to create one; create or join one in the Astro UI, or ask an Organization Owner to invite you, then run astro login again"))
	}
	if input.Unanswered(err) {
		return false, err
	}
	return create, nil
}

// bootstrapOrganization creates a brand-new account's first organization and
// workspace, the same call the web onboarding makes. The org name comes from
// the email's local part; nothing else about the account exists yet to name
// it after.
func bootstrapOrganization() error {
	// The caller's context is stale: writeToContext persists through
	// SetContextKey, which writes the config file and never the struct. Read
	// the context back so the token is the one this login just minted.
	c, err := context.GetCurrentContext()
	if err != nil {
		return err
	}
	localPart, _, _ := strings.Cut(c.UserEmail, "@")
	orgName := strings.Trim(orgNameForbidden.ReplaceAllString(localPart, "-"), "-")
	if len(orgName) < minOrgNameLen {
		orgName += "-org"
	}
	if len(orgName) > maxOrgNameLen {
		orgName = orgName[:maxOrgNameLen]
	}

	body, err := json.Marshal(map[string]any{
		"organization": map[string]any{"name": orgName},
		"workspace":    map[string]any{"name": "Default"},
	})
	if err != nil {
		return err
	}
	addr := domainutil.URLOnHost("https", config.APIHostFor(c.Domain), "private/v1alpha1/create-organization-and-workspace")
	doOptions := &httputil.DoOptions{
		Context: http_context.Background(),
		Headers: map[string]string{
			"Content-Type":              "application/json",
			"Authorization":             c.Token,
			"X-Astro-Client-Identifier": "cli",
		},
		Path:   addr,
		Method: http.MethodPost,
		Data:   body,
	}
	res, err := httpClient.Do(doOptions)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	// httputil.Do already turns 4xx and 5xx into an error. A create call may
	// answer 201, so accept every 2xx and reject the rest.
	if res.StatusCode < http.StatusOK || res.StatusCode >= http.StatusMultipleChoices {
		out, _ := io.ReadAll(res.Body) //nolint:errcheck // the status line already names the failure; the body is best-effort detail
		return fmt.Errorf("creating your Organization failed (HTTP %d): %s", res.StatusCode, string(out))
	}
	return nil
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

// CheckUserSession checks the client status after a successful login. Callers
// outside a fresh login reuse it, and none of them sign up, so it answers the
// zero-organization question by asking the user.
func CheckUserSession(c *config.Context, astroV1Client astrov1.APIClient, out io.Writer) error {
	return checkUserSession(c, astroV1Client, out, false)
}

func checkUserSession(c *config.Context, astroV1Client astrov1.APIClient, out io.Writer, signup bool) error {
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
	if errors.Is(err, ErrorNoOrganization) {
		// A zero-org login is either a brand-new account (create its first
		// org) or someone waiting on an invite (creating would burn their
		// one trial-org slot) — only they know which, so ask. --signup
		// preselects yes; it already declared the intent.
		create := signup
		if !create {
			var askErr error
			if create, askErr = askToCreateOrganization(); askErr != nil {
				return askErr
			}
		}
		if !create {
			return err
		}
		fmt.Fprintln(out, "Creating your Organization…")
		if bootstrapErr := bootstrapOrganization(); bootstrapErr != nil {
			return bootstrapErr
		}
		activeOrg, err = resolveActiveOrg(c, astroV1Client)
	}
	if err != nil {
		return err
	}

	orgProduct := "HYBRID"
	if activeOrg.Product != nil {
		orgProduct = fmt.Sprintf("%s", *activeOrg.Product) //nolint:staticcheck // renders the typed Product enum as a plain string
	}
	err = c.SetOrganizationContext(activeOrg.Id, orgProduct)
	if err != nil {
		return err
	}
	workspaces, err := workspace.GetWorkspaces(astroV1Client)
	if err != nil {
		return err
	}
	// The notes below are login progress, so stderr: this also runs inside any
	// command's login check, where stdout is the command's own output.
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
		fmt.Fprintf(os.Stderr, configSetDefaultWorkspace, w.Name)
	}
	if len(workspaces) > 1 {
		// try to switch to last used workspace in context
		w, isSwitched, err := switchToLastUsedWorkspace(c, workspaces)
		if err != nil {
			return err
		}
		if !isSwitched {
			// show switch menu with available workspace IDs
			fmt.Fprintln(os.Stderr, "\n"+cliChooseWorkspace)
			if err := pickWorkspace(astroV1Client, out); err != nil {
				fmt.Fprint(os.Stderr, cliSetWorkspaceExample)
			}
		} else {
			fmt.Fprintf(os.Stderr, configSetDefaultWorkspace, w.Name)
		}
	}
	return nil
}

// pickWorkspace asks which Workspace a login uses. The picker is the
// question, so it is drawn on stderr with its intro; the context the switch
// leaves is the result, on out.
func pickWorkspace(astroV1Client astrov1.APIClient, out io.Writer) error {
	if _, err := workspace.SwitchTo("", astroV1Client, os.Stderr); err != nil {
		return err
	}
	return config.PrintCurrentCloudContext(out)
}

// ShouldSignup reports whether a login to domain should open the sign-up screen
// rather than the sign-in screen. It says yes when the CLI holds nothing for
// that domain, which is the state a first-run user is in. Only production takes
// new accounts this way: the other environments are Astronomer's own, and
// whoever logs in to them already has an account.
func ShouldSignup(domain string) bool {
	domain = domainutil.FormatDomain(domain)
	return domain == domainutil.DefaultDomain && shouldSignup(context.GetContext, domain)
}

// getContext is a parameter, not a direct call, so a test does not need a real ~/.astro.
func shouldSignup(getContext func(domain string) (config.Context, error), domain string) bool {
	c, err := getContext(domain)
	if err != nil {
		return true
	}
	// Only a login to this domain writes these, so any one of them means the
	// account exists. An expired token counts as much as a fresh one: it is
	// stale, not proof that the user never signed up.
	return c.Token == "" && c.RefreshToken == "" && c.Organization == "" &&
		c.Workspace == "" && c.LastUsedWorkspace == "" && c.UserEmail == ""
}

// Login handles authentication to astronomer api and registry. Unless force,
// signup or a token asks for a new login, it first tries the login already
// saved for domain and opens the browser only when that login no longer works.
func Login(domain, token string, astroV1Client astrov1.APIClient, out io.Writer, shouldDisplayLoginLink, signup, force bool) error {
	return login(domain, token, astroV1Client, out, shouldDisplayLoginLink, signup, force, false)
}

// LoginCommand is Login for a person who ran astro login (or astro auth
// login): it works in a run that may not ask (CI, --non-interactive), where it
// prints the login link and waits for the browser's callback, since running the
// command is the consent to log in. Login is for a login another command starts
// because it found none, and that one is refused in such a run.
func LoginCommand(domain, token string, astroV1Client astrov1.APIClient, out io.Writer, shouldDisplayLoginLink, signup, force bool) error {
	return login(domain, token, astroV1Client, out, shouldDisplayLoginLink, signup, force, true)
}

func login(domain, token string, astroV1Client astrov1.APIClient, out io.Writer, shouldDisplayLoginLink, signup, force, explicit bool) error {
	domain = domainutil.FormatDomain(domain)
	authConfig, err := FetchDomainAuthConfig(domain)
	if err != nil {
		return err
	}

	if token == "" && !force && !signup {
		if res, ok := authenticator.savedLogin(domain, authConfig); ok {
			// stderr: this can run inside any command's login check, where
			// stdout is the command's own output (one object under -o json).
			fmt.Fprintf(os.Stderr, "Using your saved login for %s\n", domain)
			return completeLogin(domain, authConfig, res, astroV1Client, out, false)
		}
	}

	// A browser login another command starts asks on stderr and then waits: on
	// Enter at a terminal, on the browser's callback otherwise. A run that may
	// not ask is refused before anything is printed. An explicit astro login is
	// not asked anything: it prints the link and waits for the callback.
	if token == "" && !explicit {
		var refused *input.RequiredError
		switch err := input.MayAsk("Log in to Astro"); {
		case errors.As(err, &refused):
			return fmt.Errorf("%w; %s; set ASTRO_API_TOKEN, or run astro login in a terminal", ErrLoginNeeded, refused.Reason)
		case errors.Is(err, input.ErrInterrupted):
			// An interrupted run starts no login: it is ending.
			return err
		}
	}

	// Welcome User
	fmt.Fprint(os.Stderr, "Welcome to the Astro CLI\n")
	fmt.Fprint(os.Stderr, "To learn more about Astro, go to https://www.astronomer.io/docs\n")

	var res Result
	if token == "" {
		res, err = authenticator.authDeviceLogin(authConfig, shouldDisplayLoginLink, signup, force)
		if err != nil {
			return err
		}
	} else {
		fmt.Fprint(os.Stderr, "Logging in with an OAuth token. It expires in 1 hour and does not refresh.\n")
		res = Result{
			AccessToken: token,
			ExpiresIn:   3600,
		}
	}

	// fetch user info base on access token
	userInfo, err := authenticator.userInfoRequester(authConfig, res.AccessToken)
	if err != nil {
		return err
	}
	// set email base on userinfo so it always match with access token
	res.UserEmail = userInfo.Email

	return completeLogin(domain, authConfig, res, astroV1Client, out, signup)
}

// Switch points the CLI at domain using the login saved for it, and never opens
// a browser. With no working login it still switches, and says how to log in.
func Switch(domain string, astroV1Client astrov1.APIClient, out io.Writer) error {
	domain = domainutil.FormatDomain(domain)
	authConfig, fetchErr := FetchDomainAuthConfig(domain)
	if fetchErr == nil {
		if res, ok := authenticator.savedLogin(domain, authConfig); ok {
			return completeLogin(domain, authConfig, res, astroV1Client, out, false)
		}
	}
	if err := context.Switch(domain); err != nil {
		return err
	}
	if fetchErr != nil {
		fmt.Fprintf(out, "Switched to %s, but could not check its login: %s\n", domain, fetchErr)
		return nil
	}
	fmt.Fprintf(out, "Switched to %s, but there is no working login for it. Run 'astro login %s' to log in.\n", domain, domain)
	return nil
}

// savedLogin also looks at the other hosts on the same identity provider
// tenant, where a login to one works for the rest.
func (a *Authenticator) savedLogin(domain string, authConfig Config) (Result, bool) {
	var candidates []config.Context
	if c, err := context.GetContext(domain); err == nil {
		candidates = append(candidates, c)
	}
	sharing, _ := config.ContextsSharingLogin(authConfig.DomainURL, authConfig.ClientID) //nolint:errcheck // an unreadable config only leaves fewer logins to try
	candidates = append(candidates, sharing...)
	tried := map[[2]string]bool{}
	for i := range candidates {
		login := [2]string{candidates[i].Token, candidates[i].RefreshToken}
		if tried[login] {
			continue
		}
		tried[login] = true
		if res, ok := a.workingLogin(&candidates[i], authConfig); ok {
			return res, true
		}
	}
	return Result{}, false
}

// workingLogin tries the saved access token before the refresh token. An access
// token userinfo rejects, such as an API token an older build saved from
// ASTRO_API_TOKEN, still leaves the refresh token to try.
func (a *Authenticator) workingLogin(c *config.Context, authConfig Config) (Result, bool) {
	expiry, _ := c.GetExpiresIn() //nolint:errcheck // a missing expiry reads as zero, which is expired
	if accessToken := strings.TrimSpace(strings.TrimPrefix(c.Token, "Bearer ")); accessToken != "" && time.Now().Add(AccessTokenRefreshMargin).Before(expiry) {
		res := Result{AccessToken: accessToken, RefreshToken: c.RefreshToken, ExpiresIn: int64(time.Until(expiry).Seconds())}
		if a.withOwner(authConfig, &res) {
			return res, true
		}
	}
	if c.RefreshToken == "" {
		return Result{}, false
	}
	tok, err := refreshAccessToken(authConfig, c.RefreshToken)
	if err != nil {
		return Result{}, false
	}
	res := Result{AccessToken: tok.AccessToken, RefreshToken: cmp.Or(tok.RefreshToken, c.RefreshToken), ExpiresIn: tok.ExpiresIn}
	ok := a.withOwner(authConfig, &res)
	return res, ok
}

func (a *Authenticator) withOwner(authConfig Config, res *Result) bool {
	userInfo, err := a.userInfoRequester(authConfig, res.AccessToken)
	if err != nil {
		return false
	}
	res.UserEmail = userInfo.Email
	return true
}

func completeLogin(domain string, authConfig Config, res Result, astroV1Client astrov1.APIClient, out io.Writer, signup bool) error {
	err := context.Switch(domain)
	if err != nil {
		return err
	}
	c, err := context.GetCurrentContext()
	if err != nil {
		return err
	}

	err = c.SetAuthTenant(authConfig.DomainURL, authConfig.ClientID)
	if err != nil {
		return err
	}
	err = res.writeToContext(&c)
	if err != nil {
		return err
	}

	// Progress, so stderr: this also runs inside any command's login check,
	// where stdout is the command's own output (one object under -o json).
	fmt.Fprintf(os.Stderr, "Logging in as %s\n", ansi.ForStderr().Green(res.UserEmail))

	err = checkUserSession(&c, astroV1Client, out, signup)
	if err != nil {
		return err
	}

	fmt.Fprintln(os.Stderr, registryAuthSuccessMsg)
	return nil
}

// Logout logs a user out of an Astro domain, and out of every other domain on
// its identity provider tenant. It clears every credential those contexts hold
// (access token, refresh token, email and expiry) in one write, so no live
// token is left behind in the config file, and unsets the current context when
// that domain was the current one. A domain with no login is an error rather
// than a stub context written for it and a success reported.
func Logout(domain string, out io.Writer) error {
	// Login stores cloud.astronomer.io under astronomer.io, so look it up the
	// same way, and name what the user typed when there is none.
	given := domain
	domain = domainutil.FormatDomain(domain)
	c, err := context.GetContext(domain)
	if err != nil {
		return fmt.Errorf("could not find a login for %s: %w", given, err)
	}

	if err := c.SignOut(); err != nil {
		return fmt.Errorf("could not clear the credentials for %s: %w", given, err)
	}

	// Logging out of another domain leaves the current one selected
	if err := config.ResetCurrentContextFor(domain); err != nil {
		return fmt.Errorf("could not reset the current context: %w", err)
	}

	fmt.Fprintln(out, "Logged out of Astronomer")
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
		return Config{}, errors.New("invalid domain for Astro login; to log in to APC, switch context with astro context switch")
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
		return Config{}, errors.New("could not fetch the login configuration; try again or contact Astronomer Support")
	}

	var authConfig Config
	err = json.NewDecoder(res.Body).Decode(&authConfig)
	if err != nil {
		return Config{}, fmt.Errorf("cannot decode response: %w", err)
	}

	return authConfig, nil
}
