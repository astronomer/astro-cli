package cmd

import (
	"bytes"
	"errors"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/astronomer/astro-cli/astro-client-v1"
	"github.com/astronomer/astro-cli/config"
	astroContext "github.com/astronomer/astro-cli/context"
	"github.com/astronomer/astro-cli/houston"
	testUtil "github.com/astronomer/astro-cli/pkg/testing"
)

func (s *CmdSuite) TestAuthRootCommand() {
	testUtil.InitTestConfig(testUtil.LocalPlatform)
	output, err := executeCommand("login", "--help")
	s.NoError(err)
	s.Contains(output, "Authenticate to Astro or APC")
}

// A login to a domain it has no context for asks the domain's Houston first:
// one that answers logs in to APC and is never asked for an Astro API. Any
// other is asked whether it serves the Astro API. One that does is saved with
// its API host and logs in to Astro; one that does not logs in to APC and is
// not asked again.
func (s *CmdSuite) TestLoginFindsAnAstroDomain() {
	testUtil.InitTestConfig(testUtil.CloudPlatform)
	var asked []string
	previous, previousHouston := detectAPIHost, houstonAnswers
	s.T().Cleanup(func() { detectAPIHost, houstonAnswers = previous, previousHouston })
	houstonAnswers = func(domain string) bool { return domain == "houston.example.net" }
	detectAPIHost = func(domain string) (string, bool) {
		asked = append(asked, domain)
		if domain == "env1.foo.example.com" {
			return "env1.api.foo.example.com", true
		}
		return "", false
	}
	var astro, apc []string
	cloudLogin = func(domain, token string, astroV1Client astrov1.APIClient, out io.Writer, shouldDisplayLoginLink bool) error {
		astro = append(astro, domain)
		return nil
	}
	apcLogin = func(domain string, oAuthOnly bool, username, password, token, houstonVersion string, client houston.ClientInterface, out io.Writer) error {
		apc = append(apc, domain)
		return (&config.Context{Domain: domain}).SetContext()
	}

	buf := new(bytes.Buffer)
	s.NoError(login(&cobra.Command{}, []string{"env1.foo.example.com"}, nil, buf))
	s.NoError(login(&cobra.Command{}, []string{"apc.example.net"}, nil, buf))
	s.NoError(login(&cobra.Command{}, []string{"apc.example.net"}, nil, buf))
	s.NoError(login(&cobra.Command{}, []string{"astronomer.io"}, nil, buf))
	s.NoError(login(&cobra.Command{}, []string{"houston.example.net"}, nil, buf))

	s.Equal([]string{"env1.foo.example.com", "astronomer.io"}, astro)
	s.Equal([]string{"apc.example.net", "apc.example.net", "houston.example.net"}, apc)
	s.Equal([]string{"env1.foo.example.com", "apc.example.net"}, asked, "astronomer.io, a saved context and a domain whose Houston answers are never asked")
	s.Equal("env1.api.foo.example.com", config.SavedAPIHost("env1.foo.example.com"))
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
	cloudLogin = func(domain, token string, astroV1Client astrov1.APIClient, out io.Writer, shouldDisplayLoginLink bool) error {
		astro = append(astro, domain)
		return nil
	}

	s.NoError(login(&cobra.Command{}, []string{"env2.foo.example.com"}, nil, new(bytes.Buffer)))
	s.Equal([]string{"env2.foo.example.com"}, astro)
	s.Equal("env2.api.foo.example.com", config.SavedAPIHost("env2.foo.example.com"))
	saved, err := older.GetContext()
	s.NoError(err)
	s.Equal("org-id", saved.Organization, "the rest of the context is kept")
}

func (s *CmdSuite) TestLogin() {
	buf := new(bytes.Buffer)
	cloudDomain := "astronomer.io"
	apcDomain := "apc.example.net"

	cloudLogin = func(domain, token string, astroV1Client astrov1.APIClient, out io.Writer, shouldDisplayLoginLink bool) error {
		s.Equal(cloudDomain, domain)
		return nil
	}

	apcLogin = func(domain string, oAuthOnly bool, username, password, token, houstonVersion string, client houston.ClientInterface, out io.Writer) error {
		s.Equal(apcDomain, domain)
		return nil
	}

	// cloud login success
	login(&cobra.Command{}, []string{cloudDomain}, nil, buf)

	// software login success
	testUtil.InitTestConfig(testUtil.Initial)
	login(&cobra.Command{}, []string{apcDomain}, nil, buf)

	// no domain, cloud login
	testUtil.InitTestConfig(testUtil.CloudPlatform)
	login(&cobra.Command{}, []string{}, nil, buf)

	// no domain, software login
	testUtil.InitTestConfig(testUtil.SoftwarePlatform)
	login(&cobra.Command{}, []string{}, nil, buf)

	// no domain, no current context set
	config.ResetCurrentContext()
	login(&cobra.Command{}, []string{}, nil, buf)

	testUtil.InitTestConfig(testUtil.LocalPlatform)
	apcDomain = "software.astronomer.io"
	login(&cobra.Command{}, []string{apcDomain}, nil, buf)
	s.Contains(buf.String(), "To login to APC follow the instructions below. If you are attempting to login in to Astro cancel the login and run 'astro login'.\n\n")
}

// --token-login reaches the APC login, with the domain given or the current
// context's, as it reaches the Astro one: before, the APC login was handed no
// token and asked for one interactively, which a CI job cannot answer.
func (s *CmdSuite) TestLoginPassesTheTokenToAPC() {
	origAPCLogin, origToken := apcLogin, token
	defer func() { apcLogin, token = origAPCLogin, origToken }()

	var got []string
	apcLogin = func(domain string, oAuthOnly bool, username, password, token, houstonVersion string, client houston.ClientInterface, out io.Writer) error {
		got = append(got, token)
		return nil
	}
	token = "ci-token"

	testUtil.InitTestConfig(testUtil.Initial)
	s.NoError(login(&cobra.Command{}, []string{"apc.example.net"}, nil, new(bytes.Buffer)))
	testUtil.InitTestConfig(testUtil.SoftwarePlatform)
	s.NoError(login(&cobra.Command{}, []string{}, nil, new(bytes.Buffer)))
	s.Equal([]string{"ci-token", "ci-token"}, got)
}

// A token login asks for nothing, so --oauth with it is refused rather than
// silently ignored.
func (s *CmdSuite) TestLoginRefusesTokenWithOAuth() {
	testUtil.InitTestConfig(testUtil.SoftwarePlatform)
	_, err := executeCommand("login", "apc.example.net", "--token-login", "ci-token", "--oauth")
	s.ErrorContains(err, "[token-login oauth]")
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
	apcLogout = func(domain string) {
		s.Equal(apcDomain, domain)
	}

	// cloud logout success
	err := logout(&cobra.Command{}, []string{localDomain}, os.Stdout)
	s.NoError(err)

	// a cloud logout that fails fails the command, so it exits non-zero
	cloudLogoutErr = errors.New("failed to clear the credentials")
	err = logout(&cobra.Command{}, []string{localDomain}, os.Stdout)
	s.ErrorIs(err, cloudLogoutErr)
	cloudLogoutErr = nil

	// software logout success
	err = logout(&cobra.Command{}, []string{apcDomain}, os.Stdout)
	s.NoError(err)

	// no domain, cloud logout
	testUtil.InitTestConfig(testUtil.LocalPlatform)
	err = logout(&cobra.Command{}, []string{}, os.Stdout)
	s.NoError(err)

	// no domain, software logout
	testUtil.InitTestConfig(testUtil.SoftwarePlatform)
	err = logout(&cobra.Command{}, []string{}, os.Stdout)
	s.NoError(err)

	// no domain, no current context set
	config.ResetCurrentContext()
	err = logout(&cobra.Command{}, []string{}, os.Stdout)
	s.EqualError(err, "no context set, have you authenticated to Astro or APC? Run astro login and try again")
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

	err = printAuthToken(&cobra.Command{}, "", buf)
	s.NoError(err)
	s.Equal(expectedToken+"\n", buf.String())

	// Test with token without Bearer prefix
	buf.Reset()
	err = c.SetContextKey("token", expectedToken)
	s.NoError(err)

	err = printAuthToken(&cobra.Command{}, "", buf)
	s.NoError(err)
	s.Equal(expectedToken+"\n", buf.String())

	// Test with no token (not authenticated)
	buf.Reset()
	err = c.SetContextKey("token", "")
	s.NoError(err)

	err = printAuthToken(&cobra.Command{}, "", buf)
	s.EqualError(err, "no token found. Please run 'astro login' to authenticate")

	// Test with no current context set
	buf.Reset()
	config.ResetCurrentContext()
	err = printAuthToken(&cobra.Command{}, "", buf)
	s.Error(err)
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
	err = printAuthToken(&cobra.Command{}, c.Domain, buf)
	s.NoError(err)
	s.Equal(expectedToken+"\n", buf.String())

	// Test with non-existent context
	buf.Reset()
	err = printAuthToken(&cobra.Command{}, "nonexistent.domain.com", buf)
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
