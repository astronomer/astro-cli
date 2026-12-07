package cmd

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	apcAuth "github.com/astronomer/astro-cli/apc/auth"
	astrov1 "github.com/astronomer/astro-cli/astro-client-v1"
	cloudAuth "github.com/astronomer/astro-cli/cloud/auth"
	"github.com/astronomer/astro-cli/config"
	"github.com/astronomer/astro-cli/context"
	"github.com/astronomer/astro-cli/pkg/domainutil"
)

var (
	shouldDisplayLoginLink bool
	token                  string
	oAuth                  bool

	cloudLogin  = cloudAuth.Login
	cloudLogout = cloudAuth.Logout
	apcLogin    = apcAuth.Login
	apcLogout   = apcAuth.Logout
	// detectAPIHost finds the Astro API of a domain login has not seen, so
	// the login knows whether it is an Astro or an APC one.
	detectAPIHost = cloudAuth.DetectAPIHost
	// houstonAnswers reports whether domain's Houston answers the auth config
	// query an APC login starts with, so an APC domain is never asked for an
	// Astro API.
	houstonAnswers = func(domain string) bool {
		_, err := houstonClient.GetAuthConfig(&config.Context{Domain: domain})
		return err == nil
	}
)

// newLoginCommand is a top-level alias for "astro auth login" kept for backward compatibility.
func newLoginCommand(astroV1Client astrov1.APIClient, out io.Writer) *cobra.Command {
	cmd := newAuthLoginCommand(astroV1Client, out)
	cmd.Long = "Authenticate to Astro or APC. This is an alias for 'astro auth login'."
	return cmd
}

// newLogoutCommand is a top-level alias for "astro auth logout" kept for backward compatibility.
func newLogoutCommand(out io.Writer) *cobra.Command {
	cmd := newAuthLogoutCommand(out)
	cmd.Long = "Log out of Astronomer. This is an alias for 'astro auth logout'."
	return cmd
}

// rememberAstroDomain finds and saves the Astro API host of a domain login has
// none saved for, which makes it an Astro context from here on: a new domain
// whose Houston does not answer, or an Astro context saved before hosts were.
// A domain with a context from an APC login is not asked.
func rememberAstroDomain(domain string) error {
	if domain == domainutil.DefaultDomain || domain == domainutil.LocalDomain || config.SavedAPIHost(domain) != "" {
		return nil
	}
	c := config.Context{Domain: domain}
	exists := c.ContextExists()
	if exists && !config.IsSavedAstroContext(domain) || !exists && houstonAnswers(domain) {
		return nil
	}
	host, ok := detectAPIHost(domain)
	if !ok {
		return nil
	}
	if !exists {
		if err := c.SetContext(); err != nil {
			return err
		}
	}
	return c.SetAPIHost(host)
}

func login(cmd *cobra.Command, args []string, astroV1Client astrov1.APIClient, out io.Writer) error {
	// Silence Usage as we have now validated command input
	cmd.SilenceUsage = true

	if len(args) == 1 {
		// A domain other than astronomer.io is an Astro one when its Astro API
		// answers; the host is saved, so later commands know without asking.
		if err := rememberAstroDomain(domainutil.FormatDomain(args[0])); err != nil {
			return err
		}
		// check if user provided a valid cloud domain
		if !context.IsCloudDomain(args[0]) {
			// get the domain from context as an extra check
			ctx, _ := context.GetCurrentContext()
			if context.IsCloudDomain(ctx.Domain) {
				fmt.Fprintf(out, "To login to APC follow the instructions below. If you are attempting to login in to Astro cancel the login and run 'astro login'.\n\n")
			}
			return apcLogin(args[0], oAuth, "", "", token, houstonVersion, houstonClient, out)
		}
		return cloudLogin(args[0], token, astroV1Client, out, shouldDisplayLoginLink)
	}
	// Log back into the current context in case no domain is passed
	ctx, err := context.GetCurrentContext()
	if err != nil || ctx.Domain == "" {
		// Default case when no domain is passed, and error getting current context
		return cloudLogin(domainutil.DefaultDomain, token, astroV1Client, out, shouldDisplayLoginLink)
	} else if context.IsCloudDomain(ctx.Domain) {
		return cloudLogin(ctx.Domain, token, astroV1Client, out, shouldDisplayLoginLink)
	}
	return apcLogin(ctx.Domain, oAuth, "", "", token, houstonVersion, houstonClient, out)
}

func logout(cmd *cobra.Command, args []string, out io.Writer) error {
	var domain string
	if len(args) == 1 {
		domain = args[0]
	} else {
		c, err := context.GetCurrentContext()
		if err != nil {
			return err
		}
		domain = c.Domain
	}

	// Silence Usage as we have now validated command input
	cmd.SilenceUsage = true

	if context.IsCloudDomain(domain) {
		return cloudLogout(domain, out)
	}
	apcLogout(domain)
	return nil
}

func newAuthRootCmd(astroV1Client astrov1.APIClient, out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Manage authentication to Astronomer",
		Long:  "Commands for authenticating to Astro or APC",
	}
	cmd.AddCommand(
		newAuthLoginCommand(astroV1Client, out),
		newAuthLogoutCommand(out),
		newAuthTokenCommand(out),
	)
	return cmd
}

func newAuthLoginCommand(astroV1Client astrov1.APIClient, out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "login [BASEDOMAIN]",
		Short: "Log in to Astronomer",
		Long:  "Authenticate to Astro or APC",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return login(cmd, args, astroV1Client, out)
		},
	}

	cmd.Flags().BoolVarP(&shouldDisplayLoginLink, "login-link", "l", false, "Get login link to login on a separate device for cloud CLI login")
	cmd.Flags().StringVarP(&token, "token-login", "t", "", "Login with a token, with no browser or prompt: for Astro and APC, such as in CI/CD")
	cmd.Flags().BoolVarP(&oAuth, "oauth", "o", false, "Do not prompt for local auth for APC login")
	// A token login asks for nothing, so --oauth would be silently ignored.
	cmd.MarkFlagsMutuallyExclusive("token-login", "oauth")
	return cmd
}

func newAuthLogoutCommand(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "logout",
		Short: "Log out of Astronomer",
		Long:  "Log out of Astronomer",
		RunE: func(cmd *cobra.Command, args []string) error {
			return logout(cmd, args, out)
		},
		Args: cobra.MaximumNArgs(1),
	}
	return cmd
}

func newAuthTokenCommand(out io.Writer) *cobra.Command {
	var tokenDomain string
	cmd := &cobra.Command{
		Use:   "token",
		Short: "Print the authentication token",
		Long:  "Print the current authentication token to standard output. This is useful for using the token in scripts or CI/CD pipelines.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return printAuthToken(cmd, tokenDomain, out)
		},
	}
	cmd.Flags().StringVarP(&tokenDomain, "domain", "d", "", "Print the token for a specific context domain instead of the current context")
	return cmd
}

func printAuthToken(cmd *cobra.Command, contextDomain string, out io.Writer) error {
	// Silence Usage as we have now validated command input
	cmd.SilenceUsage = true

	var c config.Context
	var err error
	if contextDomain != "" {
		c, err = context.GetContext(contextDomain)
	} else {
		c, err = context.GetCurrentContext()
	}
	if err != nil {
		return err
	}

	if c.Token == "" {
		return fmt.Errorf("no token found. Please run 'astro login' to authenticate")
	}

	rawToken := strings.TrimPrefix(c.Token, "Bearer ")
	fmt.Fprintln(out, rawToken)
	return nil
}
