package cmd

import (
	"bytes"
	"slices"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/suite"

	"github.com/astronomer/astro-cli/config"
	testUtil "github.com/astronomer/astro-cli/pkg/testing"
)

type CmdSuite struct {
	suite.Suite
}

func TestCmd(t *testing.T) {
	suite.Run(t, new(CmdSuite))
}

// detectsAstro makes a login's probe find the Astro API of each domain given,
// at api.<domain>, for the rest of the test.
func (s *CmdSuite) detectsAstro(domains ...string) {
	previous := detectAPIHost
	s.T().Cleanup(func() { detectAPIHost = previous })
	detectAPIHost = func(domain string) (string, bool) {
		if slices.Contains(domains, domain) {
			return "api." + domain, true
		}
		return "", false
	}
}

// savedAstro saves a context for each domain given with its Astro API host,
// as a login to it would.
func (s *CmdSuite) savedAstro(domains ...string) {
	for _, d := range domains {
		c := config.Context{Domain: d, APIHost: "api." + d}
		s.Require().NoError(c.SetContext())
	}
}

func executeCommandC(args ...string) (c *cobra.Command, output string, err error) {
	testUtil.SetupOSArgsForGinkgo()
	buf := new(bytes.Buffer)
	rootCmd := NewRootCmd()
	rootCmd.SetOut(buf)
	rootCmd.SetArgs(args)
	c, err = rootCmd.ExecuteC()
	return c, buf.String(), err
}

func executeCommand(args ...string) (output string, err error) {
	_, output, err = executeCommandC(args...)
	return output, err
}

func (s *CmdSuite) TestRootCommandLocal() {
	testUtil.InitTestConfig(testUtil.LocalPlatform)
	output, err := executeCommand()
	s.NoError(err)
	s.Contains(output, "astro [command]")
	//
	//// Software root command
	testUtil.InitTestConfig(testUtil.SoftwarePlatform)
	output, err = executeCommand()
	s.NoError(err)
	s.Contains(output, "astro [command]")
	s.Contains(output, "--verbosity")
}

func (s *CmdSuite) TestRootCommandCloudContext() {
	testUtil.InitTestConfig(testUtil.LocalPlatform)
	s.withVersion("1.0.0")
	output, err := executeCommand("help")
	s.NoError(err)
	s.Contains(output, "astro [command]")
	s.Contains(output, "completion")
	s.Contains(output, "deploy")
	s.Contains(output, "deployment")
	s.Contains(output, "help")
	s.Contains(output, "version")
	s.Contains(output, "workspace")
	s.Contains(output, "run")
	s.NotContains(output, "Run flow commands")
	// The removal stub still answers when typed; it is not listed.
	s.NotContains(output, "dev")
	s.Contains(output, "Develop locally:")
	s.Contains(output, "Inspect Airflow:")
	s.Contains(output, "Ship:")
	s.Contains(output, "Manage Astro:")
	s.Contains(output, "Set up the CLI:")
	s.NotContains(output, "Additional Commands:")
}

func (s *CmdSuite) TestRootCompletionCommand() {
	testUtil.InitTestConfig(testUtil.LocalPlatform)
	shells := []string{"bash", "fish", "zsh", "powershell"}
	for _, shell := range shells {
		_, err := executeCommand("completion", shell)
		s.NoError(err)
	}
}

func (s *CmdSuite) TestRootCommandSoftwareContext() {
	testUtil.InitTestConfig(testUtil.SoftwarePlatform)
	s.withVersion("1.0.0")
	output, err := executeCommand("help")
	s.NoError(err)
	s.Contains(output, "astro [command]")
	s.Contains(output, "completion")
	s.Contains(output, "help")
	s.Contains(output, "version")
	s.Contains(output, "workspace")
	s.Contains(output, "user")
	s.Contains(output, "deploy")
	s.Contains(output, "deployment")
	s.Contains(output, "run")
	s.NotContains(output, "Run flow commands")
	s.NotContains(output, "dev")
	// The APC branch adds `user` and `team`; an unclassified command would
	// land here instead of in a group.
	s.NotContains(output, "Additional Commands:")
}
