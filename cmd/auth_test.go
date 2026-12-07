package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v4"
	"github.com/spf13/cobra"
	"github.com/zalando/go-keyring"

	"github.com/astronomer/astro-cli/cmd/cliout"
	"github.com/astronomer/astro-cli/config"
	astroContext "github.com/astronomer/astro-cli/context"
	"github.com/astronomer/astro-cli/internal/platform/apc/houston"
	astroAuth "github.com/astronomer/astro-cli/internal/platform/astro/auth"
	"github.com/astronomer/astro-cli/internal/platform/astro/clients/astrov1"
	"github.com/astronomer/astro-cli/pkg/secrets"
	testUtil "github.com/astronomer/astro-cli/pkg/testing"
)

func (s *CmdSuite) TestAuthRootCommand() {
	testUtil.InitTestConfig(testUtil.LocalPlatform)
	output, err := executeCommand("login", "--help")
	s.NoError(err)
	s.Contains(output, "Authenticate to Astro or APC")
	s.Contains(output, "--signup")
	s.Contains(output, "--signin")
	s.Contains(output, "--force")
}

func (s *CmdSuite) TestAuthTokenHasForce() {
	testUtil.InitTestConfig(testUtil.LocalPlatform)
	output, err := executeCommand("auth", "token", "--help")
	s.NoError(err)
	s.Contains(output, "--force")
}

func (s *CmdSuite) TestLogin() {
	buf := new(bytes.Buffer)
	cloudDomain := "astronomer.io"
	apcDomain := "apc.example.net"

	cloudLogin = func(domain, token string, astroV1Client astrov1.APIClient, out io.Writer, shouldDisplayLoginLink, signup, force bool) error {
		s.Equal(cloudDomain, domain)
		return nil
	}

	apcLogin = func(domain string, oAuthOnly bool, username, password, token, houstonVersion string, client houston.ClientInterface, out io.Writer) error {
		s.Equal(apcDomain, domain)
		return nil
	}

	// cloud login success
	login([]string{cloudDomain}, nil, buf)

	// software login success
	testUtil.InitTestConfig(testUtil.Initial)
	login([]string{apcDomain}, nil, buf)

	// no domain, cloud login
	testUtil.InitTestConfig(testUtil.CloudPlatform)
	login([]string{}, nil, buf)

	// no domain, software login
	testUtil.InitTestConfig(testUtil.SoftwarePlatform)
	login([]string{}, nil, buf)

	// no domain, no current context set
	config.ResetCurrentContext()
	login([]string{}, nil, buf)

	testUtil.InitTestConfig(testUtil.LocalPlatform)
	apcDomain = "software.astronomer.io"
	login([]string{apcDomain}, nil, buf)
	s.Contains(buf.String(), "Follow the instructions below to log in to APC. To log in to Astro instead, cancel and run astro login.\n\n")
}

func (s *CmdSuite) TestLoginSignup() {
	testUtil.InitTestConfig(testUtil.CloudPlatform)
	s.T().Cleanup(func() { signup, signin, token = false, false, "" })

	var got bool
	cloudLogin = func(domain, token string, astroV1Client astrov1.APIClient, out io.Writer, shouldDisplayLoginLink, signupFlag, force bool) error {
		got = signupFlag
		return nil
	}
	buf := new(bytes.Buffer)

	// The config holds a context for astronomer.io and none for foo.example.com.
	const knownDomain, newDomain = "astronomer.io", "foo.example.com"
	s.detectsAstro(newDomain)

	signup, signin = true, false
	s.NoError(login([]string{knownDomain}, nil, buf))
	s.True(got)

	signup, signin = false, true
	s.NoError(login([]string{newDomain}, nil, buf))
	s.False(got)

	signup, signin = false, false
	s.NoError(login([]string{knownDomain}, nil, buf))
	s.False(got)

	// Only production takes new accounts, so another environment signs in even
	// with nothing saved for it.
	s.NoError(login([]string{newDomain}, nil, buf))
	s.False(got)
}

func (s *CmdSuite) TestLoginSignupNewProductionAccount() {
	// The config holds a context for foo.example.com and none for astronomer.io.
	testUtil.InitTestConfig(testUtil.CloudFooPlatform)
	s.T().Cleanup(func() { token = "" })

	var got bool
	cloudLogin = func(domain, token string, astroV1Client astrov1.APIClient, out io.Writer, shouldDisplayLoginLink, signupFlag, force bool) error {
		got = signupFlag
		return nil
	}
	buf := new(bytes.Buffer)

	s.NoError(login([]string{"astronomer.io"}, nil, buf))
	s.True(got)

	// A token login opens no browser, so it stays on the sign-in path.
	token = "a-token"
	s.NoError(login([]string{"astronomer.io"}, nil, buf))
	s.False(got)
}

func (s *CmdSuite) TestLoginToAnAstroDomain() {
	testUtil.InitTestConfig(testUtil.CloudPlatform)
	var got string
	cloudLogin = func(domain, token string, astroV1Client astrov1.APIClient, out io.Writer, shouldDisplayLoginLink, signup, force bool) error {
		got = domain
		return nil
	}
	apcLogin = func(domain string, oAuthOnly bool, username, password, token, houstonVersion string, client houston.ClientInterface, out io.Writer) error {
		s.Fail("an Astro domain went to APC login", domain)
		return nil
	}
	s.detectsAstro("foo.example.com", "env12345.foo.example.com")
	tests := map[string]string{
		"astronomer.io":            "astronomer.io",
		"foo.example.com":          "foo.example.com",
		"env12345.foo.example.com": "env12345.foo.example.com",
	}
	for name, want := range tests {
		s.NoError(login([]string{name}, nil, new(bytes.Buffer)))
		s.Equal(want, got, name)
	}
	s.Equal("api.foo.example.com", config.SavedAPIHost("foo.example.com"), "the login saves the API host it found")
	s.Empty(config.SavedAPIHost("astronomer.io"), "astronomer.io needs none")
}

// A domain whose Astro API does not answer logs in to APC, and a domain with
// a context already is not asked again.
func (s *CmdSuite) TestLoginToADomainWithNoAstroAPIIsAPC() {
	testUtil.InitTestConfig(testUtil.CloudPlatform)
	var asked []string
	previous := detectAPIHost
	s.T().Cleanup(func() { detectAPIHost = previous })
	detectAPIHost = func(domain string) (string, bool) {
		asked = append(asked, domain)
		return "", false
	}
	cloudLogin = func(domain, token string, astroV1Client astrov1.APIClient, out io.Writer, shouldDisplayLoginLink, signup, force bool) error {
		s.Fail("an APC domain went to Astro login", domain)
		return nil
	}
	var got string
	apcLogin = func(domain string, oAuthOnly bool, username, password, token, houstonVersion string, client houston.ClientInterface, out io.Writer) error {
		got = domain
		return (&config.Context{Domain: domain}).SetContext()
	}
	s.NoError(login([]string{"apc.example.net"}, nil, new(bytes.Buffer)))
	s.Equal("apc.example.net", got)
	s.NoError(login([]string{"apc.example.net"}, nil, new(bytes.Buffer)))
	s.Equal([]string{"apc.example.net"}, asked, "a saved APC context is not probed again")
	s.Empty(config.SavedAPIHost("apc.example.net"))
}

// An Astro login saved before API hosts were is still an Astro context, by
// its organization, and the next login to it finds and saves the host.
func (s *CmdSuite) TestLoginFindsTheAPIOfAnOlderAstroLogin() {
	testUtil.InitTestConfig(testUtil.CloudPlatform)
	older := config.Context{Domain: "env2.foo.example.com", Organization: "org-id", Token: "token"}
	s.Require().NoError(older.SetContext())
	s.True(astroContext.IsCloudDomain("env2.foo.example.com"), "its organization makes it Astro")

	previous, previousHouston := detectAPIHost, houstonAnswers
	s.T().Cleanup(func() { detectAPIHost, houstonAnswers = previous, previousHouston })
	houstonAnswers = func(domain string) bool {
		s.Fail("an Astro context's Houston was asked", domain)
		return false
	}
	detectAPIHost = func(string) (string, bool) { return "env2.api.foo.example.com", true }
	var astro []string
	cloudLogin = func(domain, token string, astroV1Client astrov1.APIClient, out io.Writer, shouldDisplayLoginLink, signup, force bool) error {
		astro = append(astro, domain)
		return nil
	}

	s.NoError(login([]string{"env2.foo.example.com"}, nil, new(bytes.Buffer)))
	s.Equal([]string{"env2.foo.example.com"}, astro)
	s.Equal("env2.api.foo.example.com", config.SavedAPIHost("env2.foo.example.com"))
	saved, err := older.GetContext()
	s.NoError(err)
	s.Equal("org-id", saved.Organization, "the rest of the context is kept")
}

// A domain whose Houston answers logs in to APC without its Astro API being
// asked about: an APC login sends nothing it did not send before.
func (s *CmdSuite) TestLoginToADomainWhoseHoustonAnswersIsAPC() {
	testUtil.InitTestConfig(testUtil.CloudPlatform)
	previous, previousHouston := detectAPIHost, houstonAnswers
	s.T().Cleanup(func() { detectAPIHost, houstonAnswers = previous, previousHouston })
	houstonAnswers = func(string) bool { return true }
	detectAPIHost = func(domain string) (string, bool) {
		s.Fail("an APC domain was asked for an Astro API", domain)
		return "", false
	}
	cloudLogin = func(domain, token string, astroV1Client astrov1.APIClient, out io.Writer, shouldDisplayLoginLink, signup, force bool) error {
		s.Fail("an APC domain went to Astro login", domain)
		return nil
	}
	var got string
	apcLogin = func(domain string, oAuthOnly bool, username, password, token, houstonVersion string, client houston.ClientInterface, out io.Writer) error {
		got = domain
		return nil
	}
	s.NoError(login([]string{"apc.example.net"}, nil, new(bytes.Buffer)))
	s.Equal("apc.example.net", got)
}

// A domain that is not a host alone is refused as a usage error before either
// login runs, or the APC platform-version probe sends anything: spliced into
// the API's URL, a user, a port or a path would move the login to another host.
func (s *CmdSuite) TestLoginRefusesADomainThatIsNotAHost() {
	testUtil.InitTestConfig(testUtil.CloudPlatform)
	cloudLogin = func(domain, token string, astroV1Client astrov1.APIClient, out io.Writer, shouldDisplayLoginLink, signup, force bool) error {
		s.Fail("Astro login ran", domain)
		return nil
	}
	apcLogin = func(domain string, oAuthOnly bool, username, password, token, houstonVersion string, client houston.ClientInterface, out io.Writer) error {
		s.Fail("APC login ran", domain)
		return nil
	}
	for _, domain := range []string{"astro.example.com@other.invalid", "astro.example.invalid:8443", "other.invalid/astro.example.com"} {
		err := login([]string{domain}, nil, new(bytes.Buffer))
		s.Require().Error(err, domain)
		s.Contains(err.Error(), "is not a domain", domain)
		s.True(cliout.IsUsage(err), "%s: a usage error", domain)
	}
}

func (s *CmdSuite) TestLoginForce() {
	testUtil.InitTestConfig(testUtil.CloudPlatform)
	var got bool
	cloudLogin = func(domain, token string, astroV1Client astrov1.APIClient, out io.Writer, shouldDisplayLoginLink, signup, force bool) error {
		got = force
		return nil
	}

	s.T().Cleanup(func() { forceLogin = false })
	buf := new(bytes.Buffer)

	s.NoError(login([]string{"astronomer.io"}, nil, buf))
	s.False(got)

	forceLogin = true
	s.NoError(login([]string{"astronomer.io"}, nil, buf))
	s.True(got)
	s.NoError(login([]string{}, nil, buf))
	s.True(got)
}

// --vault lets a login kept in the config for an older CLI back into the
// local secrets vault; without it the login stays in the config.
func (s *CmdSuite) TestLoginVault() {
	testUtil.InitTestConfig(testUtil.CloudPlatform)
	keyring.MockInit()
	l, err := secrets.NewLogins(filepath.Join(s.T().TempDir(), "secrets"))
	s.Require().NoError(err)
	s.T().Cleanup(config.UseLoginsForTesting(l))
	cloudLogin = func(domain, token string, astroV1Client astrov1.APIClient, out io.Writer, shouldDisplayLoginLink, signup, force bool) error {
		return nil
	}
	s.T().Cleanup(func() { loginInVault = false })
	buf := new(bytes.Buffer)

	// A config file of the test's own on disk, whose time the older CLI's
	// write below sets.
	prevFile := config.HomeConfigFile
	s.T().Cleanup(func() { config.HomeConfigFile = prevFile })
	config.HomeConfigFile = filepath.Join(s.T().TempDir(), "config.yaml")
	s.Require().NoError(os.WriteFile(config.HomeConfigFile, nil, 0o600))
	cfg, key := config.HomeConfigFile, "astronomer_io"
	older := secrets.Login{Token: "Bearer older-access", RefreshToken: "older-refresh"}
	l.Save(cfg, key, secrets.Login{Token: "Bearer first-access", RefreshToken: "first-refresh"})
	// An older CLI logged in over the vault's login, writing the config after
	// the vault entry.
	later := time.Now().Add(time.Minute)
	s.Require().NoError(os.Chtimes(cfg, later, later))
	l.Resolve(cfg, key, older)
	inVault := secrets.Login{Token: secrets.LoginInVault}

	s.NoError(login([]string{"astronomer.io"}, nil, buf))
	s.True(l.Save(cfg, key, older) == older, "without --vault the login left the config")

	loginInVault = true
	// Spelled the way the login page's address is, which the login saves
	// under astronomer.io.
	s.NoError(login([]string{"cloud.astronomer.io"}, nil, buf))
	s.True(l.Save(cfg, key, older) == inVault, "--vault did not let the login back into the vault")
}

func (s *CmdSuite) TestLoginSignupAndSigninConflict() {
	testUtil.InitTestConfig(testUtil.CloudPlatform)
	s.T().Cleanup(func() { signup, signin = false, false })

	_, err := executeCommand("login", "--signup", "--signin")
	s.ErrorContains(err, "[signup signin]")
}

// A token login asks for nothing, so --oauth with it is refused rather than
// silently ignored.
func (s *CmdSuite) TestLoginTokenAndOAuthConflict() {
	testUtil.InitTestConfig(testUtil.SoftwarePlatform)
	s.T().Cleanup(func() { token, oAuth = "", false })

	_, err := executeCommand("login", "apc.example.net", "--token-login", "ci-token", "--oauth")
	s.ErrorContains(err, "[token-login oauth]")
}

// --token-login reaches the APC login, with the domain given or the current
// context's, as it reaches the Astro one: before, the APC login was handed no
// token and asked for one interactively, which a CI job cannot answer.
func (s *CmdSuite) TestLoginPassesTheTokenToAPC() {
	origAPCLogin, origToken := apcLogin, token
	s.T().Cleanup(func() { apcLogin, token = origAPCLogin, origToken })

	var got []string
	apcLogin = func(domain string, oAuthOnly bool, username, password, token, houstonVersion string, client houston.ClientInterface, out io.Writer) error {
		got = append(got, token)
		return nil
	}
	token = "ci-token"

	testUtil.InitTestConfig(testUtil.Initial)
	s.NoError(login([]string{"apc.example.net"}, nil, new(bytes.Buffer)))
	testUtil.InitTestConfig(testUtil.SoftwarePlatform)
	s.NoError(login([]string{}, nil, new(bytes.Buffer)))
	s.Equal([]string{"ci-token", "ci-token"}, got)
}

// A sign-up that still needs the email address verified worked. Say so and exit
// zero: a caller that reads a non-zero exit as "try again" would sign up twice.
func (s *CmdSuite) TestLoginEmailVerificationPending() {
	testUtil.InitTestConfig(testUtil.CloudPlatform)
	cloudLogin = func(domain, token string, astroV1Client astrov1.APIClient, out io.Writer, shouldDisplayLoginLink, signupFlag, force bool) error {
		return astroAuth.ErrEmailVerificationPending
	}

	buf := new(bytes.Buffer)
	err := login([]string{"astronomer.io"}, nil, buf)
	s.NoError(err)
	s.Contains(buf.String(), "Check your inbox for a verification email")
	s.Contains(buf.String(), "run 'astro login' to finish signing in")
}

func (s *CmdSuite) TestLogout() {
	localDomain := "localhost"
	apcDomain := "apc.example.net"

	origCloudLogout, origAPCLogout := cloudLogout, apcLogout
	defer func() { cloudLogout, apcLogout = origCloudLogout, origAPCLogout }()

	var cloudLogoutErr error
	cloudLogout = func(domain string, out io.Writer) error {
		s.Equal(localDomain, domain)
		return cloudLogoutErr
	}
	var apcLogoutErr error
	apcLogout = func(domain string) error {
		s.Equal(apcDomain, domain)
		return apcLogoutErr
	}

	// cloud logout success
	err := logout([]string{localDomain}, os.Stdout)
	s.NoError(err)

	// a cloud logout that fails fails the command, so it exits non-zero
	cloudLogoutErr = errors.New("failed to clear the credentials")
	err = logout([]string{localDomain}, os.Stdout)
	s.ErrorIs(err, cloudLogoutErr)
	cloudLogoutErr = nil

	// software logout success
	err = logout([]string{apcDomain}, os.Stdout)
	s.NoError(err)

	// an APC logout that fails fails the command too
	apcLogoutErr = errors.New("failed to find a login")
	err = logout([]string{apcDomain}, os.Stdout)
	s.ErrorIs(err, apcLogoutErr)
	apcLogoutErr = nil

	// no domain, cloud logout
	testUtil.InitTestConfig(testUtil.LocalPlatform)
	err = logout([]string{}, os.Stdout)
	s.NoError(err)

	// no domain, software logout
	testUtil.InitTestConfig(testUtil.SoftwarePlatform)
	err = logout([]string{}, os.Stdout)
	s.NoError(err)

	// no domain, no current context set
	config.ResetCurrentContext()
	err = logout([]string{}, os.Stdout)
	s.EqualError(err, "no context set; run astro login and try again")
}

func (s *CmdSuite) TestLogoutOfAnAstroDomain() {
	var loggedOut string
	cloudLogout = func(domain string, out io.Writer) error {
		loggedOut = domain
		return nil
	}
	apcLogout = func(domain string) error {
		s.Fail("an Astro domain must not reach the APC logout", domain)
		return nil
	}
	testUtil.InitTestConfig(testUtil.CloudPlatform)
	s.savedAstro("foo.example.com", "env41523.foo.example.com")

	for short, host := range map[string]string{"astronomer.io": "astronomer.io", "foo.example.com": "foo.example.com", "env41523.foo.example.com": "env41523.foo.example.com"} {
		s.NoError(logout([]string{short}, io.Discard))
		s.Equal(host, loggedOut)
	}
}

func (s *CmdSuite) TestAuthToken() {
	buf := new(bytes.Buffer)

	// Test with valid token (with Bearer prefix)
	testUtil.InitTestConfig(testUtil.CloudPlatform)
	c, err := config.GetCurrentContext()
	s.NoError(err)
	expectedToken := "test-token-12345"
	err = c.SetContextKey("token", "Bearer "+expectedToken)
	s.NoError(err)

	err = printAuthToken("", false, textTo(buf))
	s.NoError(err)
	s.Equal(expectedToken+"\n", buf.String())

	// Test with token without Bearer prefix
	buf.Reset()
	err = c.SetContextKey("token", expectedToken)
	s.NoError(err)

	err = printAuthToken("", false, textTo(buf))
	s.NoError(err)
	s.Equal(expectedToken+"\n", buf.String())

	// Test with no token (not authenticated)
	buf.Reset()
	err = c.SetContextKey("token", "")
	s.NoError(err)

	err = printAuthToken("", false, textTo(buf))
	s.EqualError(err, "no token found; run astro login")

	// Test with no current context set
	buf.Reset()
	config.ResetCurrentContext()
	err = printAuthToken("", false, textTo(buf))
	s.Error(err)
}

// runAuthToken runs `astro auth token` with args the way main runs it.
func runAuthToken(args ...string) (stdout, stderr string, err error) {
	return runCommands(func(out io.Writer) []*cobra.Command {
		auth := &cobra.Command{Use: "auth"}
		auth.AddCommand(newAuthTokenCommand(out))
		return []*cobra.Command{auth}
	}, append([]string{"auth", "token"}, args...)...)
}

func (s *CmdSuite) TestAuthTokenOutput() {
	login := func(token string) config.Context {
		testUtil.InitTestConfig(testUtil.CloudPlatform)
		c, err := config.GetCurrentContext()
		s.Require().NoError(err)
		s.Require().NoError(c.SetContextKey("token", token))
		return c
	}

	s.Run("text is the bare token, for $(astro auth token)", func() {
		login("Bearer the-token")
		stdout, stderr, err := runAuthToken()
		s.NoError(err)
		s.Empty(stderr)
		s.Equal("the-token\n", stdout)
	})

	// signed is a token whose own claims say when it expires, or say nothing.
	signed := func(exp *time.Time) string {
		claims := jwt.RegisteredClaims{Subject: "someone"}
		if exp != nil {
			claims.ExpiresAt = jwt.NewNumericDate(*exp)
		}
		tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte("k"))
		s.Require().NoError(err)
		return tok
	}

	s.Run("json publishes the token, its domain and the expiry it states", func() {
		exp := time.Now().Add(time.Hour).Truncate(time.Second).UTC()
		token := signed(&exp)
		c := login("Bearer " + token)
		s.Require().NoError(c.SetExpiresIn(7200), "what the config records is not the token's word")
		stdout, stderr, err := runAuthToken("-o", "json")
		s.NoError(err)
		s.Empty(stderr)
		got := decodeOne[authToken](s, stdout)
		s.Equal(token, got.Token)
		s.Equal("astronomer.io", got.Domain)
		s.Require().NotNil(got.ExpiresAt)
		s.True(exp.Equal(*got.ExpiresAt), "%v, want %v", got.ExpiresAt, exp)
	})

	s.Run("json falls back to the expiry a saved login recorded", func() {
		c := login("Bearer the-token")
		s.Require().NoError(c.SetExpiresIn(3600))
		stdout, _, err := runAuthToken("-o", "json")
		s.NoError(err)
		got := decodeOne[authToken](s, stdout)
		s.Equal("the-token", got.Token)
		s.Require().NotNil(got.ExpiresAt, "a browser login's token need not be a JWT this reads")
		s.WithinDuration(time.Now().Add(time.Hour), *got.ExpiresAt, time.Minute)
		var raw struct {
			ExpiresAt string `json:"expires_at"`
		}
		s.Require().NoError(json.Unmarshal([]byte(stdout), &raw))
		s.True(strings.HasSuffix(raw.ExpiresAt, "Z"), "published in UTC: %s", raw.ExpiresAt)
	})

	s.Run("json leaves expires_at out for an ASTRO_API_TOKEN that states none, however it is written", func() {
		token := signed(nil)
		for _, env := range []string{token, "bearer " + token, token + " ", "Bearer\t Bearer " + token + "\n"} {
			c := login("")
			s.T().Setenv("ASTRO_API_TOKEN", env)
			// What the login check does with such a token: the variable as
			// given, and a year, made up.
			s.Require().NoError(c.UseEnvironmentLogin("Bearer "+env, time.Now().AddDate(1, 0, 0)))
			stdout, _, err := runAuthToken("-o", "json")
			s.NoError(err)
			s.NotContains(stdout, "expires_at", "ASTRO_API_TOKEN=%q", env)
		}
	})

	s.Run("json leaves expires_at out when nothing says", func() {
		login("the-token")
		stdout, _, err := runAuthToken("-o", "json")
		s.NoError(err)
		s.Equal(authToken{Token: "the-token", Domain: "astronomer.io"}, decodeOne[authToken](s, stdout))
		s.NotContains(stdout, "expires_at")
	})

	s.Run("json with no login fails as unauthenticated", func() {
		login("")
		stdout, stderr, err := runAuthToken("-o", "json")
		s.ErrorIs(err, errNoAuthToken)
		s.Empty(stderr)
		failure := decodeOne[cliout.ErrorObject](s, stdout)
		s.Equal(KindUnauthenticated, failure.Kind)
		s.Equal(1, failure.Code)
	})
}

func (s *CmdSuite) TestAuthTokenWithContext() {
	buf := new(bytes.Buffer)

	// Set up a specific context with a token
	testUtil.InitTestConfig(testUtil.CloudPlatform)
	c, err := config.GetCurrentContext()
	s.NoError(err)
	expectedToken := "context-specific-token"
	err = c.SetContextKey("token", "Bearer "+expectedToken)
	s.NoError(err)

	// Retrieve token using explicit context domain
	err = printAuthToken(c.Domain, false, textTo(buf))
	s.NoError(err)
	s.Equal(expectedToken+"\n", buf.String())

	// Test with non-existent context
	buf.Reset()
	err = printAuthToken("nonexistent.domain.com", false, textTo(buf))
	s.Error(err)
}

func (s *CmdSuite) TestAuthRootCmd() {
	testUtil.InitTestConfig(testUtil.LocalPlatform)
	output, err := executeCommand("auth", "--help")
	s.NoError(err)
	s.Contains(output, "Commands for authenticating to Astro or APC")

	// Test auth login subcommand exists
	output, err = executeCommand("auth", "login", "--help")
	s.NoError(err)
	s.Contains(output, "Authenticate to Astro or APC")

	// Test auth logout subcommand exists
	output, err = executeCommand("auth", "logout", "--help")
	s.NoError(err)
	s.Contains(output, "Log out of Astronomer")

	// Test auth token subcommand exists
	output, err = executeCommand("auth", "token", "--help")
	s.NoError(err)
	s.Contains(output, "Print the current authentication token")
	s.Contains(output, "--domain")
}
