package config

import (
	"bytes"
	"time"

	"github.com/spf13/afero"

	"github.com/astronomer/astro-cli/pkg/input"
)

var err error

func (s *Suite) TestGetCurrentContextError() {
	fs := afero.NewMemMapFs()
	configRaw := []byte(`cloud:
  api:
    port: "443"
    protocol: https
    ws_protocol: wss
local:
  enabled: true
  host: http://example.com:8871/v1
`)
	err = afero.WriteFile(fs, HomeConfigFileForTesting(), configRaw, 0o777)
	InitConfig(fs)
	_, err = GetCurrentContext()
	s.EqualError(err, "no context set; run astro login and try again")
}

// The API host a login saved outlives a rewrite of its context that does not
// name one. The hosts listed are those saved, and api.<domain> for an Astro
// context saved before hosts were (example.com and test.com here, which have
// an organization); a context with neither, as an APC login saves, is not.
func (s *Suite) TestAPIHostIsKept() {
	initTestConfig()
	c := Context{Domain: "foo.example.com", APIHost: "api.foo.example.com"}
	s.NoError(c.SetContext())
	s.NoError((&Context{Domain: "foo.example.com", UserEmail: "someone@example.com"}).SetContext())
	s.Equal("api.foo.example.com", SavedAPIHost("foo.example.com"))
	s.Equal("api.foo.example.com", APIHostFor("foo.example.com"))
	s.Equal("api.bar.example.com", APIHostFor("bar.example.com"), "a domain with none saved is api.<domain>")
	s.NoError((&Context{Domain: "env1.foo.example.com"}).SetContext())
	s.NoError((&Context{Domain: "env1.foo.example.com"}).SetAPIHost("env1.api.foo.example.com"))
	s.NoError((&Context{Domain: "apc.example.net"}).SetContext())
	s.Equal([]string{"api.example.com", "api.foo.example.com", "api.test.com", "env1.api.foo.example.com"}, SavedAPIHosts())
	s.True(IsSavedAstroContext("example.com"))
	s.True(IsSavedAstroContext("env1.foo.example.com"))
	s.False(IsSavedAstroContext("apc.example.net"))
	s.False(IsSavedAstroContext("unsaved.example.com"))
}

func (s *Suite) TestPrintContext() {
	defer input.ForceTerminalWriters()() // pins the layout a person reads; the piped form has its own test
	fs := afero.NewMemMapFs()
	configRaw := []byte(`cloud:
  api:
    port: "443"
    protocol: https
    ws_protocol: wss
local:
  enabled: true
  host: http://example.com:8871/v1
context: example_com
contexts:
  example_com:
    domain: example.com
    token: token
    last_used_workspace: ck05r3bor07h40d02y2hw4n4v
    workspace: ck05r3bor07h40d02y2hw4n4v
`)
	err = afero.WriteFile(fs, HomeConfigFileForTesting(), configRaw, 0o777)
	InitConfig(fs)

	ctx := Context{
		Token:             "token",
		LastUsedWorkspace: "ck05r3bor07h40d02y2hw4n4v",
		Workspace:         "ck05r3bor07h40d02y2hw4n4v",
		Domain:            "example.com",
	}
	buf := new(bytes.Buffer)
	err = ctx.PrintCloudContext(buf)
	s.NoError(err)
	expected := " CONTROLPLANE                        WORKSPACE                           \n example.com                         ck05r3bor07h40d02y2hw4n4v           \n"
	s.Equal(expected, buf.String())
}

func (s *Suite) TestPrintContextNA() {
	defer input.ForceTerminalWriters()() // pins the layout a person reads; the piped form has its own test
	fs := afero.NewMemMapFs()
	configRaw := []byte(`cloud:
  api:
    port: "443"
    protocol: https
    ws_protocol: wss
local:
  enabled: true
  host: http://example.com:8871/v1
context: example_com
contexts:
  example_com:
    domain: example.com
    token: token
    last_used_workspace: ck05r3bor07h40d02y2hw4n4v
    workspace:
`)
	err = afero.WriteFile(fs, HomeConfigFileForTesting(), configRaw, 0o777)
	InitConfig(fs)

	ctx := Context{
		Token:             "token",
		LastUsedWorkspace: "ck05r3bor07h40d02y2hw4n4v",
		Workspace:         "",
		Domain:            "example.com",
	}
	buf := new(bytes.Buffer)
	err = ctx.PrintCloudContext(buf)
	s.NoError(err)
	expected := " CONTROLPLANE                        WORKSPACE                           \n example.com                         N/A                                 \n"
	s.Equal(expected, buf.String())
}

func (s *Suite) TestGetCurrentContext() {
	fs := afero.NewMemMapFs()
	configRaw := []byte(`cloud:
  api:
    port: "443"
    protocol: https
    ws_protocol: wss
local:
  enabled: true
  host: http://example.com:8871/v1
context: example_com
contexts:
  example_com:
    domain: example.com
    token: token
    last_used_workspace: ck05r3bor07h40d02y2hw4n4v
    workspace: ck05r3bor07h40d02y2hw4n4v
`)
	err = afero.WriteFile(fs, HomeConfigFileForTesting(), configRaw, 0o777)
	InitConfig(fs)
	ctx, err := GetCurrentContext()
	s.NoError(err)
	s.Equal("example.com", ctx.Domain)
	s.Equal("token", ctx.Token)
	s.Equal("ck05r3bor07h40d02y2hw4n4v", ctx.Workspace)
}

// CurrentWorkspace reads the current context's workspace without resolving
// its login, which GetCurrentContext does: no keyring, vault or config
// rewrite. "" when the context sets none, and an error with no context or
// one that cannot be read.
func (s *Suite) TestCurrentWorkspaceNeverResolvesTheLogin() {
	resolved, restore := CountLoginResolutions()
	defer restore()

	fs := afero.NewMemMapFs()
	s.NoError(afero.WriteFile(fs, HomeConfigFileForTesting(), []byte(`context: example_com
contexts:
  example_com:
    domain: example.com
    token: token
    workspace: ck05r3bor07h40d02y2hw4n4v
  other_com:
    domain: other.com
  scalar_com: not-a-context
`), 0o777))
	InitConfig(fs)
	ws, err := CurrentWorkspace()
	s.NoError(err)
	s.Equal("ck05r3bor07h40d02y2hw4n4v", ws)
	s.Zero(resolved(), "CurrentWorkspace resolved the login")

	_, err = GetCurrentContext()
	s.NoError(err)
	s.Equal(1, resolved(), "the counter sees the resolution GetCurrentContext makes")

	s.T().Setenv("ASTRO_DOMAIN", "other.com")
	ws, err = CurrentWorkspace()
	s.NoError(err)
	s.Empty(ws)
	s.T().Setenv("ASTRO_DOMAIN", "missing.com")
	_, err = CurrentWorkspace()
	s.ErrorIs(err, ErrNotConnected)
	// An entry that is not a context cannot be read, as GetCurrentContext
	// cannot read it, rather than read as one that sets no workspace.
	s.T().Setenv("ASTRO_DOMAIN", "scalar.com")
	_, err = CurrentWorkspace()
	s.Error(err)
	s.Equal(1, resolved())
}

func (s *Suite) TestGetCurrentContext_WithDomainOverride() {
	fs := afero.NewMemMapFs()
	configRaw := []byte(`cloud:
  api:
    port: "443"
    protocol: https
    ws_protocol: wss
local:
  enabled: true
  host: http://example.com:8871/v1
context: example_com
contexts:
  example_com:
    domain: example.com
    token: token
    last_used_workspace: ck05r3bor07h40d02y2hw4n4v
    workspace: ck05r3bor07h40d02y2hw4n4v
  stage_example_com:
    domain: stage.example.com
    token: token
    last_used_workspace: ck05r3bor07h40d02y2hw4n4w
    workspace: ck05r3bor07h40d02y2hw4n4w
`)
	err = afero.WriteFile(fs, HomeConfigFileForTesting(), configRaw, 0o777)
	InitConfig(fs)
	s.T().Setenv("ASTRO_DOMAIN", "stage.example.com")
	ctx, err := GetCurrentContext()
	s.NoError(err)
	s.Equal("stage.example.com", ctx.Domain)
	s.Equal("token", ctx.Token)
	s.Equal("ck05r3bor07h40d02y2hw4n4w", ctx.Workspace)
}

func (s *Suite) TestDeleteContext() {
	fs := afero.NewMemMapFs()
	configRaw := []byte(`
context: test_com
contexts:
  example_com:
    domain: example.com
    token: token
    last_used_workspace: ck05r3bor07h40d02y2hw4n4v
    workspace: ck05r3bor07h40d02y2hw4n4v
    organization: test-org-id
  test_com:
    domain: test.com
    token: token
    last_used_workspace: ck05r3bor07h40d02y2hw4n4v
    workspace: ck05r3bor07h40d02y2hw4n4v
    organization: test-org-id
`)
	err = afero.WriteFile(fs, HomeConfigFileForTesting(), configRaw, 0o777)
	InitConfig(fs)
	ctx := Context{Domain: "example.com"}
	err := ctx.DeleteContext()
	s.NoError(err)
	s.False(ctx.ContextExists())
	s.True((&Context{Domain: "test.com"}).ContextExists())

	err = ctx.DeleteContext()
	s.ErrorIs(err, ErrContextNotExist)
	s.ErrorContains(err, "example.com")

	ctx = Context{}
	err = ctx.DeleteContext()
	s.ErrorIs(err, ErrCtxConfigErr)
}

// Before any login the config has no contexts section; deleting a context
// then is an error naming it, not a panic on the missing section.
func (s *Suite) TestDeleteContextWithoutConfig() {
	InitConfig(afero.NewMemMapFs())
	ctx := Context{Domain: "nope.example.com"}
	err := ctx.DeleteContext()
	s.ErrorIs(err, ErrContextNotExist)
	s.ErrorContains(err, "nope.example.com")
}

func (s *Suite) TestResetCurrentContext() {
	initTestConfig()
	err := ResetCurrentContext()
	s.NoError(err)
	ctx, err := GetCurrentContext()
	s.Equal("", ctx.Domain)
	s.ErrorIs(err, ErrGetHomeString)
}

func (s *Suite) TestListContexts() {
	initTestConfig()
	ctxs, err := ListContexts()
	s.NoError(err)
	context := func(domain string) Context {
		return Context{Domain: domain, Organization: "test-org-id", Workspace: "ck05r3bor07h40d02y2hw4n4v", LastUsedWorkspace: "ck05r3bor07h40d02y2hw4n4v"}
	}
	s.Equal(Contexts{Contexts: map[string]Context{"test_com": context("test.com"), "example_com": context("example.com")}}, ctxs)
}

func (s *Suite) TestSetContextKey() {
	initTestConfig()
	ctx := Context{Domain: "localhost"}
	ctx.SetContextKey("token", "test")
	outCtx, err := ctx.GetContext()
	s.NoError(err)
	s.Equal("test", outCtx.Token)
}

// Regression: viper's Set on a nested path populates its override layer with
// a partial tree, causing UnmarshalKey of the parent to drop any field not
// touched by a Set (e.g. refreshtoken). See viper#1106.
func (s *Suite) TestSetContextKey_PreservesSiblingFields() {
	fs := afero.NewMemMapFs()
	configRaw := []byte(`
context: example.com
contexts:
  example_com:
    domain: example.com
    token: Bearer old
    refreshtoken: original-refresh-token
    organization: org-id
    workspace: ws-id
`)
	err = afero.WriteFile(fs, HomeConfigFileForTesting(), configRaw, 0o777)
	s.Require().NoError(err)
	InitConfig(fs)

	ctx, err := GetCurrentContext()
	s.Require().NoError(err)
	s.Require().NoError(ctx.SetContextKey("token", "Bearer new"))
	s.Require().NoError(ctx.SetExpiresIn(3600))

	reread, err := GetCurrentContext()
	s.Require().NoError(err)
	s.Equal("Bearer new", reread.Token)
	s.Equal("original-refresh-token", reread.RefreshToken)
	s.Equal("org-id", reread.Organization)
	s.Equal("ws-id", reread.Workspace)
	s.Equal("example.com", reread.Domain)
}

func (s *Suite) TestSetSharedContextKey_SharesLoginAcrossTenant() {
	fs := afero.NewMemMapFs()
	configRaw := []byte(`
context: env1111.foo.example.com
contexts:
  env1111_foo_example_com:
    domain: env1111.foo.example.com
    auth_domain: https://sandbox.example.com/
    auth_client_id: sandbox-client
    workspace: ws-1111
    expiresin: 2000-01-01T00:00:00Z
  env2222_foo_example_com:
    domain: env2222.foo.example.com
    auth_domain: https://sandbox.example.com/
    auth_client_id: sandbox-client
    token: Bearer old
    workspace: ws-2222
  foo_example_com:
    domain: foo.example.com
    auth_domain: https://auth.foo.example.com/
    auth_client_id: dev-client
    token: Bearer dev
  env3333_foo_example_com:
    domain: env3333.foo.example.com
    token: Bearer never-recorded
`)
	s.Require().NoError(afero.WriteFile(fs, HomeConfigFileForTesting(), configRaw, 0o777))
	InitConfig(fs)

	ctx := Context{Domain: "env1111.foo.example.com"}
	s.Require().NoError(ctx.SetSharedContextKey("token", "Bearer shared"))
	s.Require().NoError(ctx.SetSharedContextKey("refreshtoken", "shared-refresh"))
	s.Require().NoError(ctx.SetSharedExpiresIn(3600))
	s.Require().NoError(ctx.SetContextKey("workspace", "ws-new"))

	InitConfig(fs)
	sibling, err := (&Context{Domain: "env2222.foo.example.com"}).GetContext()
	s.Require().NoError(err)
	s.Equal("Bearer shared", sibling.Token)
	s.Equal("shared-refresh", sibling.RefreshToken)
	s.Equal("ws-2222", sibling.Workspace)
	siblingExpiry, err := sibling.GetExpiresIn()
	s.NoError(err)
	ownExpiry, err := ctx.GetExpiresIn()
	s.NoError(err)
	s.Equal(ownExpiry, siblingExpiry)

	for domain, token := range map[string]string{"foo.example.com": "Bearer dev", "env3333.foo.example.com": "Bearer never-recorded"} {
		other, err := (&Context{Domain: domain}).GetContext()
		s.NoError(err)
		s.Equal(token, other.Token)
	}
	own, err := (&Context{Domain: "env1111.foo.example.com"}).GetContext()
	s.NoError(err)
	s.Equal("ws-new", own.Workspace)

	s.Run("a new expiry replaces the old one every time", func() {
		for i := range 20 {
			set := ctx.SetExpiresIn
			if i%2 == 0 {
				set = ctx.SetSharedExpiresIn
			}
			s.Require().NoError(set(3600))
			expiry, err := ctx.GetExpiresIn()
			s.NoError(err)
			s.True(expiry.After(time.Now()), "expiry %s is in the past", expiry)
		}
	})

	s.Run("SetContextKey keeps a login field on its own context", func() {
		s.Require().NoError(ctx.SetContextKey("token", "Bearer api-token"))
		s.Require().NoError(ctx.SetExpiresIn(3600))
		s.Require().NoError(ctx.SetContextKey("refreshtoken", ""))
		env1111, err := ctx.GetContext()
		s.NoError(err)
		s.Equal("Bearer api-token", env1111.Token)
		sibling, err := (&Context{Domain: "env2222.foo.example.com"}).GetContext()
		s.NoError(err)
		s.Equal("Bearer shared", sibling.Token)
		s.Equal("shared-refresh", sibling.RefreshToken)
	})

	s.Run("only a login field is shared", func() {
		s.ErrorIs(ctx.SetSharedContextKey("workspace", "ws-shared"), errNotLoginField)
		sibling, err := (&Context{Domain: "env2222.foo.example.com"}).GetContext()
		s.NoError(err)
		s.Equal("ws-2222", sibling.Workspace)
	})
}

func (s *Suite) TestContextsSharingLogin() {
	initTestConfig()
	s.Require().NoError((&Context{Domain: "env1111.foo.example.com"}).SetContext())
	s.Require().NoError((&Context{Domain: "env2222.foo.example.com"}).SetContext())
	s.Require().NoError((&Context{Domain: "env1111.foo.example.com"}).SetAuthTenant("https://sandbox.example.com/", "sandbox-client"))
	s.Require().NoError((&Context{Domain: "env2222.foo.example.com"}).SetAuthTenant("https://sandbox.example.com/", "other-client"))

	sharing, err := ContextsSharingLogin("https://sandbox.example.com/", "sandbox-client")
	s.NoError(err)
	s.Len(sharing, 1)
	s.Equal("env1111.foo.example.com", sharing[0].Domain)

	sharing, err = ContextsSharingLogin("", "")
	s.NoError(err)
	s.Empty(sharing)

	s.Run("a context saved without its domain field is named by its key", func() {
		fs := afero.NewMemMapFs()
		configRaw := []byte(`
contexts:
  env1111_foo_example_com:
    auth_domain: https://sandbox.example.com/
    auth_client_id: sandbox-client
`)
		s.Require().NoError(afero.WriteFile(fs, HomeConfigFileForTesting(), configRaw, 0o777))
		InitConfig(fs)

		sharing, err := ContextsSharingLogin("https://sandbox.example.com/", "sandbox-client")
		s.NoError(err)
		s.Require().Len(sharing, 1)
		s.Equal("env1111.foo.example.com", sharing[0].Domain)
	})
}

func (s *Suite) TestSetContextKey_KeepsDomainOfNewContext() {
	initTestConfig()
	ctx := Context{Domain: "env1111.foo.example.com"}
	s.Require().NoError(ctx.SetContext())
	s.Require().NoError(ctx.SetContextKey("token", "Bearer new"))

	contexts, err := ListContexts()
	s.Require().NoError(err)
	s.Equal("env1111.foo.example.com", contexts.Contexts["env1111_foo_example_com"].Domain)
}

func (s *Suite) TestSetOrganizationContext() {
	initTestConfig()
	s.Run("set organization context", func() {
		ctx := Context{Domain: "localhost"}
		ctx.SetOrganizationContext("org1", "HYBRID")
		outCtx, err := ctx.GetContext()
		s.NoError(err)
		s.Equal("org1", outCtx.Organization)
		s.Equal("HYBRID", outCtx.OrganizationProduct)
	})

	s.Run("set organization context error", func() {
		ctx := Context{Domain: ""}
		s.NoError(err)
		err = ctx.SetOrganizationContext("org1", "HYBRID")
		s.Error(err)
		s.Contains(err.Error(), "context config invalid, no domain specified")
	})
}

func (s *Suite) TestExpiresIn() {
	initTestConfig()
	ctx := Context{Domain: "localhost"}
	before := time.Now()
	err := ctx.SetExpiresIn(12)
	s.NoError(err)

	outCtx, err := ctx.GetContext()
	s.NoError(err)

	val, err := outCtx.GetExpiresIn()
	s.NoError(err)
	after := time.Now()
	s.Equal("localhost", outCtx.Domain)
	// Twelve seconds from some moment of the set: not before it began, not
	// after it ended. Inclusive at both ends, because Windows' clock can read
	// the same instant twice, which once failed a strict "now + 12s is after it".
	s.False(val.Before(before.Add(12*time.Second)), "expiry %s is before the set began + 12s", val)
	s.False(val.After(after.Add(12*time.Second)), "expiry %s is after the set ended + 12s", val)
}

// A context loaded from disk holds its expiry under "expiresin", as viper
// reads keys back lowercased. Setting it again replaces that one: written
// under "ExpiresIn" it sat beside the old one, and a read could find either.
func (s *Suite) TestExpiresInReplacesTheLoadedExpiry() {
	fs := afero.NewMemMapFs()
	s.Require().NoError(afero.WriteFile(fs, HomeConfigFileForTesting(), []byte(`
context: localhost
contexts:
  localhost:
    domain: localhost
    token: token
    expiresin: 2000-01-01T00:00:00Z
`), 0o600))
	InitConfig(fs)
	ctx := Context{Domain: "localhost"}

	for _, seconds := range []int64{60, 3600, 7200} {
		s.Require().NoError(ctx.SetExpiresIn(seconds))
		InitConfig(fs) // as the next command would load it
		got, err := ctx.GetExpiresIn()
		s.Require().NoError(err)
		s.WithinDuration(time.Now().Add(time.Duration(seconds)*time.Second), got, time.Minute, "after setting %ds", seconds)
	}
}

func (s *Suite) TestExpiresInFailure() {
	initTestConfig()
	ctx := Context{}
	err := ctx.SetExpiresIn(1)
	s.ErrorIs(err, ErrCtxConfigErr)

	val, err := ctx.GetExpiresIn()
	s.ErrorIs(err, ErrCtxConfigErr)
	s.Equal(time.Time{}, val)
}
