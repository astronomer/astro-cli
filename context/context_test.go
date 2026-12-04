package context

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/suite"

	"github.com/astronomer/astro-cli/config"
	testUtil "github.com/astronomer/astro-cli/pkg/testing"
)

type Suite struct {
	suite.Suite
}

func TestContext(t *testing.T) {
	suite.Run(t, new(Suite))
}

func (s *Suite) TestNewTableOut() {
	tab := newTableOut()
	s.NotNil(tab)
	s.Equal([]int{36, 36}, tab.Padding)
}

func (s *Suite) TestExists() {
	testUtil.InitTestConfig(testUtil.LocalPlatform)
	// Check that we don't have localhost123 in test config from testUtils.NewTestConfig()
	s.False(Exists("localhost123"))
}

func (s *Suite) TestGetCurrentContext() {
	testUtil.InitTestConfig(testUtil.LocalPlatform)
	cluster, err := GetCurrentContext()
	s.NoError(err)
	s.Equal(cluster.Domain, testUtil.GetEnv("HOST", "localhost"))
	s.Equal(cluster.Workspace, "ck05r3bor07h40d02y2hw4n4v")
	s.Equal(cluster.LastUsedWorkspace, "ck05r3bor07h40d02y2hw4n4v")
	s.Equal(cluster.Token, "token")
}

func (s *Suite) TestGetContextKeyValidContextConfig() {
	c := config.Context{Domain: "test.com"}
	key, err := c.GetContextKey()
	s.NoError(err)
	s.Equal(key, "test_com")
}

func (s *Suite) TestGetContextKeyInvalidContextConfig() {
	c := config.Context{}
	_, err := c.GetContextKey()
	s.EqualError(err, "context config invalid, no domain specified")
}

// savedAstro saves a context for each domain given with its Astro API host,
// as a login to it would.
func (s *Suite) savedAstro(domains ...string) {
	for _, d := range domains {
		c := config.Context{Domain: d, APIHost: "api." + d}
		s.Require().NoError(c.SetContext())
	}
}

func (s *Suite) TestIsCloudContext() {
	s.Run("validates cloud context based on domains", func() {
		testUtil.InitTestConfig(testUtil.CloudPlatform)
		s.savedAstro("foo.example.com", "bar.example.com", "baz.example.com", "env1234.foo.example.com", "env12345.foo.example.com", "env12346.foo.example.com")
		tests := []struct {
			name           string
			contextDomain  string
			localPlatform  string
			expectedOutput bool
		}{
			{"cloud-domain", "cloud.astronomer.io", config.CloudPlatform, true},
			{"cloud-domain", "astronomer.io", config.CloudPlatform, true},
			{"saved-astro-domain", "foo.example.com", config.CloudPlatform, true},
			{"saved-astro-domain", "cloud.foo.example.com", config.CloudPlatform, true},
			{"saved-astro-domain", "bar.example.com", config.CloudPlatform, true},
			{"saved-astro-domain", "cloud.bar.example.com", config.CloudPlatform, true},
			{"saved-astro-domain", "baz.example.com", config.CloudPlatform, true},
			{"saved-astro-domain", "cloud.baz.example.com", config.CloudPlatform, true},
			{"local-cloud", "localhost", config.CloudPlatform, true},
			{"software-domain", "dev.astrodev.com", config.SoftwarePlatform, false},
			{"software-domain", "software.test.example.org", config.SoftwarePlatform, false},
			{"local-software", "localhost", config.SoftwarePlatform, false},
			{"subdomain", "env1234.foo.example.com", config.CloudPlatform, true},
			{"subdomain", "env1234.cloud.foo.example.com", config.CloudPlatform, true},
			{"subdomain", "env12345.cloud.foo.example.com", config.CloudPlatform, true},
			{"subdomain", "env12346.cloud.foo.example.com", config.CloudPlatform, true},
			{"subdomain", "env123.cloud.qux.example.com", config.CloudPlatform, false},
			{"unsaved-domain", "qux.example.com", config.CloudPlatform, false},
		}

		for _, tt := range tests {
			SetContext(tt.contextDomain)
			Switch(tt.contextDomain)
			config.CFG.LocalPlatform.SetHomeString(tt.localPlatform)
			output := IsCloudContext()
			s.Equal(tt.expectedOutput, output, fmt.Sprintf("input: %+v", tt))
		}
	})
	s.Run("returns true when no current context is set", func() {
		// Case when no current context is set
		config.ResetCurrentContext()
		output := IsCloudContext()
		s.Equal(true, output)
	})
}

func (s *Suite) TestDelete() {
	testUtil.InitTestConfig(testUtil.LocalPlatform)
	err := Delete("astronomer.io", true)
	s.NoError(err)

	err = Delete("", false)
	s.ErrorIs(err, config.ErrCtxConfigErr)
}

func (s *Suite) TestDeleteContext() {
	testUtil.InitTestConfig(testUtil.LocalPlatform)
	err := DeleteContext(&cobra.Command{}, []string{"astronomer.io"}, false)
	s.NoError(err)
}

func (s *Suite) TestGetContext() {
	testUtil.InitTestConfig(testUtil.LocalPlatform)
	ctx, err := GetContext("localhost")
	s.NoError(err)
	s.Equal(ctx.Domain, "localhost")
}

func (s *Suite) TestSwitchContext() {
	testUtil.InitTestConfig(testUtil.LocalPlatform)
	err := SwitchContext(&cobra.Command{}, []string{"localhost"})
	s.NoError(err)
}

func (s *Suite) TestListContext() {
	testUtil.InitTestConfig(testUtil.LocalPlatform)
	SetContext("astronomer.io")
	buf := new(bytes.Buffer)
	err := ListContext(&cobra.Command{}, []string{}, buf)
	s.NoError(err)
	s.Contains(buf.String(), "localhost")
}

func (s *Suite) TestIsCloudDomain() {
	domainList := []string{
		"astronomer.io",
		"foo.example.com",
		"bar.example.com",
		"baz.example.com",
		"cloud.astronomer.io",
		"cloud.foo.example.com",
		"cloud.bar.example.com",
		"cloud.baz.example.com",
		"https://cloud.astronomer.io",
		"https://cloud.foo.example.com",
		"https://cloud.foo.example.com/",
		"https://cloud.bar.example.com",
		"https://cloud.bar.example.com/",
		"https://cloud.baz.example.com",
		"https://cloud.baz.example.com/",
		"env1234.cloud.foo.example.com",
		"env1234.foo.example.com",
		"env12345.foo.example.com",
		"env123456.foo.example.com",
		"localhost",
	}
	s.Run("returns true for valid domains", func() {
		testUtil.InitTestConfig(testUtil.CloudPlatform)
		s.savedAstro("foo.example.com", "bar.example.com", "baz.example.com", "env1234.foo.example.com", "env12345.foo.example.com", "env123456.foo.example.com")
		for _, domain := range domainList {
			actual := IsCloudDomain(domain)
			s.True(actual, domain)
		}
	})
	s.Run("returns false for invalid domains", func() {
		NotCloudList := []string{
			"cloud.prfoo.example.com",
			"env1.cloud.qux.example.com",
			"a.b.foo.example.com",
			"foo.example.com",
			"localbeast",
		}
		testUtil.InitTestConfig(testUtil.Initial)
		for _, domain := range NotCloudList {
			actual := IsCloudDomain(domain)
			s.False(actual, domain)
		}
	})
	// The localhost case is localhost itself: a host that merely contains the
	// word is someone else's, and a cloud login there would send it a token.
	s.Run("returns false for hosts that only contain localhost", func() {
		testUtil.InitTestConfig(testUtil.CloudPlatform)
		for _, domain := range []string{"localhost123", "localhost.attacker.example", "evil-localhost.io", "localhost.me"} {
			s.False(IsCloudDomain(domain), domain)
		}
	})
}
