package auth

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/suite"

	"github.com/astronomer/astro-cli/airflow"
	"github.com/astronomer/astro-cli/airflow/mocks"
	"github.com/astronomer/astro-cli/config"
	"github.com/astronomer/astro-cli/context"
	"github.com/astronomer/astro-cli/houston"
	houstonMocks "github.com/astronomer/astro-cli/houston/mocks"
	testUtil "github.com/astronomer/astro-cli/pkg/testing"
)

const (
	mockToken = "token"
)

var (
	errMockRegistry     = errors.New("some error on registry side")
	errMockHouston      = errors.New("some error on houston side")
	errInvalidWorkspace = errors.New("last used workspace id is not valid")
)

type Suite struct {
	suite.Suite

	origSwitchToLastUsedWorkspace func(client houston.ClientInterface, c *config.Context) bool
}

func TestAuth(t *testing.T) {
	suite.Run(t, new(Suite))
}

var (
	_ suite.SetupAllSuite     = (*Suite)(nil)
	_ suite.TearDownTestSuite = (*Suite)(nil)
)

func (s *Suite) SetupSuite() {
	s.origSwitchToLastUsedWorkspace = switchToLastUsedWorkspace
}

func (s *Suite) TearDownTest() {
	switchToLastUsedWorkspace = s.origSwitchToLastUsedWorkspace
}

func (s *Suite) TestBasicAuth() {
	houstonMock := new(houstonMocks.ClientInterface)
	houstonMock.On("AuthenticateWithBasicAuth", mock.Anything, mock.Anything, mock.Anything).Return(mockToken, nil)

	type args struct {
		username string
		password string
	}
	tests := []struct {
		name         string
		args         args
		want         string
		errAssertion assert.ErrorAssertionFunc
	}{
		{
			name:         "successfully authenticated",
			args:         args{username: "test", password: "test"},
			want:         mockToken,
			errAssertion: assert.NoError,
		},
		{
			name:         "successfully authenticated without password",
			args:         args{username: "test"},
			want:         mockToken,
			errAssertion: assert.NoError,
		},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			got, err := basicAuth(tt.args.username, tt.args.password, &config.Context{}, houstonMock)
			if !tt.errAssertion(s.T(), err) {
				return
			}
			s.Equal(tt.want, got)
		})
	}
	houstonMock.AssertExpectations(s.T())
}

func (s *Suite) TestSwitchToLastUsedWorkspace() {
	fs := afero.NewMemMapFs()
	configYaml := testUtil.NewTestConfig("localhost")
	afero.WriteFile(fs, config.HomeConfigFile, configYaml, 0o777)
	config.InitConfig(fs)

	type args struct {
		c         *config.Context
		workspace *houston.Workspace
		err       error
	}
	tests := []struct {
		name string
		args args
		want bool
	}{
		{
			name: "no context set",
			args: args{c: &config.Context{}},
			want: false,
		},
		{
			name: "context set, but no correct workspace set",
			args: args{c: &config.Context{LastUsedWorkspace: "test-workspace-id"}, err: errInvalidWorkspace},
			want: false,
		},
		{
			name: "workspace present, but no domain set",
			args: args{c: &config.Context{LastUsedWorkspace: "test-workspace-id"}, err: errInvalidWorkspace},
			want: false,
		},
		{
			name: "workspace present, with set domain",
			args: args{c: &config.Context{LastUsedWorkspace: "test-workspace-id", Domain: "test-domain"}, workspace: &houston.Workspace{ID: "test-workspace-id"}, err: nil},
			want: true,
		},
		{
			name: "workspace present, unable to set workspace context ",
			args: args{c: &config.Context{LastUsedWorkspace: "test-workspace-id"}, workspace: &houston.Workspace{ID: "test-workspace-id"}, err: nil},
			want: false,
		},
	}

	for _, tt := range tests {
		s.Run(tt.name, func() {
			houstonMock := new(houstonMocks.ClientInterface)

			if tt.args.c.LastUsedWorkspace != "" {
				houstonMock.On("ValidateWorkspaceID", tt.args.c.LastUsedWorkspace).Return(tt.args.workspace, tt.args.err).Once()
			}
			got := switchToLastUsedWorkspace(houstonMock, tt.args.c)
			s.Equal(tt.want, got)
		})
	}
}

func (s *Suite) TestRegistryAuthSuccess() {
	fs := afero.NewMemMapFs()
	configYaml := testUtil.NewTestConfig("localhost")
	afero.WriteFile(fs, config.HomeConfigFile, configYaml, 0o777)
	config.InitConfig(fs)

	mockRegistryHandler := new(mocks.RegistryHandler)
	registryHandlerInit = func(registry string) (airflow.RegistryHandler, error) {
		mockRegistryHandler.On("Login", mock.Anything, mock.Anything).Return(nil).Once()
		return mockRegistryHandler, nil
	}

	out := new(bytes.Buffer)
	houstonMock := new(houstonMocks.ClientInterface)
	houstonMock.On("GetAppConfig", mock.Anything).Return(&houston.AppConfig{Flags: houston.FeatureFlags{BYORegistryEnabled: false}}, nil)

	tests := []struct {
		name         string
		domain       string
		errAssertion assert.ErrorAssertionFunc
	}{
		{
			name:         "localhost domain",
			domain:       "localhost",
			errAssertion: assert.NoError,
		},
		{
			name:         "houston domain",
			domain:       "houston",
			errAssertion: assert.NoError,
		},
		{
			name:         "localhost platform domain",
			domain:       "localhost.me",
			errAssertion: assert.NoError,
		},
		{
			name:         "platform dev domain",
			domain:       "test.astro.io",
			errAssertion: assert.NoError,
		},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			ctx := config.Context{Domain: tt.domain}
			err := ctx.SetContext()
			s.NoError(err)

			err = ctx.SwitchContext()
			s.NoError(err)

			tt.errAssertion(s.T(), RegistryAuth(houstonMock, out, "", houston.GetAppConfigRequest{}))
		})
	}
	mockRegistryHandler.AssertExpectations(s.T())
}

func (s *Suite) TestRegistryAuthRegistryDomain() {
	fs := afero.NewMemMapFs()
	configYaml := testUtil.NewTestConfig("localhost")
	afero.WriteFile(fs, config.HomeConfigFile, configYaml, 0o777)
	config.InitConfig(fs)

	tests := []struct {
		name               string
		registryDomain     string
		byoRegistryDomain  string
		byoRegistryEnabled bool
		version            string
	}{
		{
			name:               "custom registry domain with byo registry enabled",
			registryDomain:     "",
			byoRegistryDomain:  "custom.registry.io/astro",
			byoRegistryEnabled: true,
			version:            "0.37.0",
		},
		{
			name:               "custom registry domain with byo registry disabled, v1.0.0",
			registryDomain:     "registry.dp01.astro.io",
			byoRegistryDomain:  "",
			byoRegistryEnabled: false,
			version:            "1.0.0",
		},
		{
			name:               "custom registry domain with byo registry disabled, v0.37.0",
			registryDomain:     "registry.astro.io",
			byoRegistryDomain:  "",
			byoRegistryEnabled: false,
			version:            "0.37.0",
		},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			ctx := config.Context{Domain: "astro.io"}
			err := ctx.SetContext()
			s.NoError(err)
			err = ctx.SwitchContext()
			s.NoError(err)

			registryDomain := tt.registryDomain
			if tt.byoRegistryEnabled {
				registryDomain, _, _ = strings.Cut(tt.byoRegistryDomain, "/")
			}

			mockRegistryHandler := new(mocks.RegistryHandler)
			mockRegistryHandler.On("Login", mock.Anything, mock.Anything).Return(nil).Once()

			registryHandlerInit = func(registry string) (airflow.RegistryHandler, error) {
				assert.Equal(s.T(), registryDomain, registry)
				return mockRegistryHandler, nil
			}

			houstonMock := new(houstonMocks.ClientInterface)
			houstonMock.On("GetAppConfig", mock.Anything).Return(&houston.AppConfig{
				Flags: houston.FeatureFlags{
					BYORegistryEnabled: tt.byoRegistryEnabled,
				},
				BYORegistryDomain: tt.byoRegistryDomain,
				Version:           tt.version,
			}, nil)

			out := new(bytes.Buffer)
			RegistryAuth(houstonMock, out, tt.registryDomain, houston.GetAppConfigRequest{})

			mockRegistryHandler.AssertExpectations(s.T())
		})
	}
}

func (s *Suite) TestRegistryAuthFailure() {
	fs := afero.NewMemMapFs()
	configYaml := testUtil.NewTestConfig(testUtil.SoftwarePlatform)
	afero.WriteFile(fs, config.HomeConfigFile, configYaml, 0o777)
	config.InitConfig(fs)

	s.Run("registry failures", func() {
		registryHandlerInit = func(registry string) (airflow.RegistryHandler, error) {
			return nil, errMockRegistry
		}

		out := new(bytes.Buffer)
		houstonMock := new(houstonMocks.ClientInterface)
		houstonMock.On("GetAppConfig", mock.Anything).Return(&houston.AppConfig{Flags: houston.FeatureFlags{BYORegistryEnabled: true}}, nil).Twice()

		err := RegistryAuth(houstonMock, out, "", houston.GetAppConfigRequest{})
		s.ErrorIs(err, errMockRegistry)

		mockRegistryHandler := new(mocks.RegistryHandler)
		registryHandlerInit = func(registry string) (airflow.RegistryHandler, error) {
			mockRegistryHandler.On("Login", mock.Anything, mock.Anything).Return(errMockRegistry).Once()
			return mockRegistryHandler, nil
		}

		err = RegistryAuth(houstonMock, out, "", houston.GetAppConfigRequest{})
		s.NoError(err)

		houstonMock.On("GetAppConfig", mock.Anything).Return(&houston.AppConfig{Flags: houston.FeatureFlags{BYORegistryEnabled: false}}, nil).Once()

		err = RegistryAuth(houstonMock, out, "", houston.GetAppConfigRequest{})
		s.ErrorIs(err, errMockRegistry)

		mockRegistryHandler.AssertExpectations(s.T())
		houstonMock.AssertExpectations(s.T())
	})

	s.Run("houston get app config failure", func() {
		out := new(bytes.Buffer)
		houstonMock := new(houstonMocks.ClientInterface)
		houstonMock.On("GetAppConfig", mock.Anything).Return(nil, errMockHouston).Once()

		err := RegistryAuth(houstonMock, out, "", houston.GetAppConfigRequest{})
		s.ErrorIs(err, errMockHouston)
		houstonMock.AssertExpectations(s.T())
	})
}

func (s *Suite) TestLoginSuccess() {
	s.Run("default without workspace pagination switch", func() {
		fs := afero.NewMemMapFs()
		configYaml := testUtil.NewTestConfig("localhost")
		afero.WriteFile(fs, config.HomeConfigFile, configYaml, 0o777)
		config.InitConfig(fs)

		houstonMock := new(houstonMocks.ClientInterface)
		houstonMock.On("GetAuthConfig", mock.Anything).Return(&houston.AuthConfig{LocalEnabled: true}, nil)
		houstonMock.On("AuthenticateWithBasicAuth", mock.Anything, mock.Anything, mock.Anything).Return(mockToken, nil)
		houstonMock.On("ListWorkspaces", nil).Return([]houston.Workspace{{ID: "test-workspace-id"}}, nil).Once()
		houstonMock.On("ValidateWorkspaceID", "test-workspace-id").Return(&houston.Workspace{ID: "test-workspace-id"}, nil).Once()

		out := &bytes.Buffer{}
		if !s.NoError(Login("localhost", false, "test", "test", "", "0.29.0", houstonMock, out)) {
			return
		}
		if gotOut := out.String(); !testUtil.StringContains([]string{"localhost"}, gotOut) {
			s.Fail("Login() = %v, want %v", gotOut, []string{"localhost"})
		}

		houstonMock.On("ListWorkspaces", nil).Return([]houston.Workspace{{ID: "ck05r3bor07h40d02y2hw4n4v"}, {ID: "test-workspace-id"}}, nil).Once()
		out = &bytes.Buffer{}
		if s.NoError(Login("localhost", false, "test", "test", "", "0.30.0", houstonMock, out)) {
			return
		}
		if gotOut := out.String(); !testUtil.StringContains([]string{"localhost", "test-workspace-id"}, gotOut) {
			s.Fail("Login() = %v, want %v", gotOut, []string{"localhost", "test-workspace-id"})
		}

		houstonMock.AssertExpectations(s.T())
	})

	s.Run("default with more than one workspace", func() {
		fs := afero.NewMemMapFs()
		configYaml := testUtil.NewTestConfig("localhost")
		afero.WriteFile(fs, config.HomeConfigFile, configYaml, 0o777)
		config.InitConfig(fs)
		config.CFG.Interactive.SetHomeString("false")
		config.CFG.PageSize.SetHomeString("100")

		defer testUtil.MockUserInput(s.T(), "1")()

		houstonMock := new(houstonMocks.ClientInterface)
		houstonMock.On("GetAuthConfig", mock.Anything).Return(&houston.AuthConfig{LocalEnabled: true}, nil)
		houstonMock.On("AuthenticateWithBasicAuth", mock.Anything).Return(mockToken, nil)
		houstonMock.On("ListWorkspaces", nil).Return([]houston.Workspace{{ID: "ck05r3bor07h40d02y2hw4n4v"}, {ID: "test-workspace-id"}}, nil).Twice()
		switchToLastUsedWorkspace = func(houstonClient houston.ClientInterface, c *config.Context) bool {
			return false
		}
		houstonMock.On("ValidateWorkspaceID", "ck05r3bor07h40d02y2hw4n4v").Return(&houston.Workspace{}, nil).Once()

		out := &bytes.Buffer{}
		if s.NoError(Login("localhost", false, "test", "test", "", "0.30.0", houstonMock, out)) {
			return
		}
		if gotOut := out.String(); !testUtil.StringContains([]string{"localhost", "test-workspace-id"}, gotOut) {
			s.Fail("Login() = %v, want %v", gotOut, []string{"localhost", "test-workspace-id"})
		}

		houstonMock.AssertExpectations(s.T())
	})

	s.Run("when interactive set to true, auto selected first workspace if returned one workspace", func() {
		fs := afero.NewMemMapFs()
		configYaml := testUtil.NewTestConfig("localhost")
		afero.WriteFile(fs, config.HomeConfigFile, configYaml, 0o777)
		config.InitConfig(fs)
		config.CFG.Interactive.SetHomeString("true")
		config.CFG.PageSize.SetHomeString("100")

		defer testUtil.MockUserInput(s.T(), "1")()

		houstonMock := new(houstonMocks.ClientInterface)
		houstonMock.On("GetAuthConfig", mock.Anything).Return(&houston.AuthConfig{LocalEnabled: true}, nil)
		houstonMock.On("AuthenticateWithBasicAuth", mock.Anything, mock.Anything, mock.Anything).Return(mockToken, nil)
		houstonMock.On("PaginatedListWorkspaces", houston.PaginatedListWorkspaceRequest{PageSize: 2, PageNumber: 0}).Return([]houston.Workspace{{ID: "ck05r3bor07h40d02y2hw4n4v"}}, nil).Once()
		switchToLastUsedWorkspace = func(houstonClient houston.ClientInterface, c *config.Context) bool {
			return false
		}

		out := &bytes.Buffer{}
		if s.NoError(Login("localhost", false, "test", "test", "", "0.30.0", houstonMock, out)) {
			return
		}
		if gotOut := out.String(); !testUtil.StringContains([]string{"localhost", "ck05r3bor07h40d02y2hw4n4v"}, gotOut) {
			s.Fail("Login() = %v, want %v", gotOut, []string{"localhost", "ck05r3bor07h40d02y2hw4n4v"})
		}

		houstonMock.AssertExpectations(s.T())
	})

	s.Run("when interactive set to true, prompt user to select workspace with pagination", func() {
		fs := afero.NewMemMapFs()
		configYaml := testUtil.NewTestConfig("localhost")
		afero.WriteFile(fs, config.HomeConfigFile, configYaml, 0o777)
		config.InitConfig(fs)
		config.CFG.Interactive.SetHomeString("true")
		config.CFG.PageSize.SetHomeString("100")

		defer testUtil.MockUserInput(s.T(), "1")()

		houstonMock := new(houstonMocks.ClientInterface)
		houstonMock.On("GetAuthConfig", mock.Anything).Return(&houston.AuthConfig{LocalEnabled: true}, nil)
		houstonMock.On("AuthenticateWithBasicAuth", mock.Anything).Return(mockToken, nil)
		houstonMock.On("PaginatedListWorkspaces", houston.PaginatedListWorkspaceRequest{PageSize: 2, PageNumber: 0}).Return([]houston.Workspace{{ID: "test-workspace-id"}, {ID: "test-workspace"}}, nil).Once()
		switchToLastUsedWorkspace = func(houstonClient houston.ClientInterface, c *config.Context) bool {
			return false
		}

		houstonMock.On("PaginatedListWorkspaces", houston.PaginatedListWorkspaceRequest{PageSize: 100, PageNumber: 0}).Return([]houston.Workspace{{ID: "test-workspace-1"}, {ID: "test-workspace-2"}}, nil).Once()
		houstonMock.On("ValidateWorkspaceID", "test-workspace-1").Return(&houston.Workspace{}, nil).Once()

		out := &bytes.Buffer{}
		if s.NoError(Login("localhost", false, "test", "test", "", "0.30.0", houstonMock, out)) {
			return
		}
		if gotOut := out.String(); !testUtil.StringContains([]string{"localhost", "test-workspace-1"}, gotOut) {
			s.Fail("Login() = %v, want %v", gotOut, []string{"localhost", "ck05r3bor07h40d02y2hw4n4v"})
		}

		houstonMock.AssertExpectations(s.T())
	})
}

// A token given with --token-login is used as given (less whitespace and a
// "Bearer " prefix), with no auth config fetched and nothing asked, and is
// kept only if Houston accepts it: a refused one leaves the login there was.
func (s *Suite) TestLoginWithToken() {
	setup := func() {
		fs := afero.NewMemMapFs()
		s.Require().NoError(afero.WriteFile(fs, config.HomeConfigFile, testUtil.NewTestConfig("localhost"), 0o600))
		config.InitConfig(fs)
	}
	currentToken := func() string {
		c, err := config.GetCurrentContext()
		s.Require().NoError(err)
		return c.Token
	}

	s.Run("a given token is saved, without asking", func() {
		setup()
		houstonMock := new(houstonMocks.ClientInterface)
		houstonMock.On("ListWorkspaces", nil).Return([]houston.Workspace{{ID: "test-workspace-id"}}, nil).Once()
		houstonMock.On("ValidateWorkspaceID", mock.Anything).Return(&houston.Workspace{ID: "test-workspace-id"}, nil).Maybe()

		s.Require().NoError(Login("localhost", false, "", "", " Bearer ci-token\n", "0.29.0", houstonMock, &bytes.Buffer{}))
		s.Equal("ci-token", currentToken())
		houstonMock.AssertNotCalled(s.T(), "GetAuthConfig", mock.Anything)
		houstonMock.AssertExpectations(s.T())
	})

	s.Run("a refused token leaves the previous login", func() {
		setup()
		c, err := config.GetCurrentContext()
		s.Require().NoError(err)
		s.Require().NoError(c.SetContextKey("token", "working-token"))

		houstonMock := new(houstonMocks.ClientInterface)
		houstonMock.On("ListWorkspaces", nil).Return(nil, errMockRegistry).Once()

		err = Login("localhost", false, "", "", "expired-token", "0.29.0", houstonMock, &bytes.Buffer{})
		s.ErrorIs(err, errMockRegistry)
		s.Equal("working-token", currentToken())
		houstonMock.AssertExpectations(s.T())
	})

	s.Run("a blank token is refused before anything is asked", func() {
		setup()
		houstonMock := new(houstonMocks.ClientInterface)
		s.ErrorIs(Login("localhost", false, "", "", "  Bearer  ", "0.29.0", houstonMock, &bytes.Buffer{}), errEmptyToken)
		houstonMock.AssertExpectations(s.T())
	})
}

// The interactive flow never hands Login an empty token to save: with basic
// auth disabled, a username yields no token, and that is an error rather
// than a wiped login.
func (s *Suite) TestResolveAuthTokenRefusesNoToken() {
	houstonMock := new(houstonMocks.ClientInterface)
	houstonMock.On("GetAuthConfig", mock.Anything).Return(&houston.AuthConfig{LocalEnabled: false}, nil).Once()
	_, err := resolveAuthToken("", "test", "test", false, &config.Context{Domain: "localhost"}, houstonMock)
	s.ErrorIs(err, errNoToken)
	houstonMock.AssertExpectations(s.T())
}

func (s *Suite) TestLoginFailure() {
	fs := afero.NewMemMapFs()
	configYaml := testUtil.NewTestConfig("software")
	afero.WriteFile(fs, config.HomeConfigFile, configYaml, 0o777)
	config.InitConfig(fs)

	s.Run("getAuthConfig failure", func() {
		houstonMock := new(houstonMocks.ClientInterface)
		houstonMock.On("GetAuthConfig", mock.Anything).Return(nil, errMockRegistry)

		out := &bytes.Buffer{}
		if !s.ErrorIs(Login("localhost", false, "test", "test", "", "0.30.0", houstonMock, out), errMockRegistry) {
			return
		}
		if gotOut := out.String(); !testUtil.StringContains([]string{"localhost"}, gotOut) {
			s.Fail("Login() = %v, want %v", gotOut, []string{"localhost"})
		}
		houstonMock.AssertExpectations(s.T())
	})

	s.Run("AuthenticateWithBasicAuth failure", func() {
		houstonMock := new(houstonMocks.ClientInterface)
		houstonMock.On("GetAuthConfig", mock.Anything).Return(&houston.AuthConfig{LocalEnabled: true}, nil)
		houstonMock.On("AuthenticateWithBasicAuth", mock.Anything).Return("", errMockRegistry)

		out := &bytes.Buffer{}
		if s.ErrorIs(Login("localhost", false, "test", "test", "", "0.30.0", houstonMock, out), errMockRegistry) {
			return
		}
		if gotOut := out.String(); !testUtil.StringContains([]string{"localhost"}, gotOut) {
			s.Fail("Login() = %v, want %v", gotOut, []string{"localhost"})
		}
		houstonMock.AssertExpectations(s.T())
	})

	s.Run("ListWorkspaces failure", func() {
		houstonMock := new(houstonMocks.ClientInterface)
		houstonMock.On("GetAuthConfig", mock.Anything).Return(&houston.AuthConfig{LocalEnabled: true}, nil)
		houstonMock.On("AuthenticateWithBasicAuth", mock.Anything, mock.Anything, mock.Anything).Return(mockToken, nil)
		houstonMock.On("ListWorkspaces", nil).Return([]houston.Workspace{}, errMockRegistry).Once()

		out := &bytes.Buffer{}
		if s.ErrorIs(Login("localhost", false, "test", "test", "", "0.30.0", houstonMock, out), errMockRegistry) {
			return
		}
		if gotOut := out.String(); !testUtil.StringContains([]string{"localhost"}, gotOut) {
			s.Fail("Login() = %v, want %v", gotOut, []string{"localhost"})
		}
		houstonMock.AssertExpectations(s.T())
	})

	s.Run("no workspace failure", func() {
		houstonMock := new(houstonMocks.ClientInterface)
		houstonMock.On("GetAuthConfig", mock.Anything).Return(&houston.AuthConfig{LocalEnabled: true}, nil)
		houstonMock.On("AuthenticateWithBasicAuth", mock.Anything).Return(mockToken, nil)
		houstonMock.On("ListWorkspaces", nil).Return([]houston.Workspace{{ID: "ck05r3bor07h40d02y2hw4n4v"}, {ID: "test-workspace-id"}}, nil)
		houstonMock.On("GetAppConfig", mock.Anything).Return(&houston.AppConfig{Flags: houston.FeatureFlags{BYORegistryEnabled: false}}, nil)

		out := &bytes.Buffer{}
		if s.NoError(Login("dev.astro.io", false, "test", "test", "", "0.30.0", houstonMock, out)) {
			return
		}
		if gotOut := out.String(); !testUtil.StringContains([]string{"dev.astro.io", "No default workspace detected"}, gotOut) {
			s.Fail("Login() = %v, want %v", gotOut, []string{"dev.astro.io", "No default workspace detected"})
		}
		houstonMock.AssertExpectations(s.T())
	})

	s.Run("registry login failure", func() {
		houstonMock := new(houstonMocks.ClientInterface)
		houstonMock.On("GetAuthConfig", mock.Anything).Return(&houston.AuthConfig{LocalEnabled: true}, nil)
		houstonMock.On("AuthenticateWithBasicAuth", mock.Anything, mock.Anything, mock.Anything).Return(mockToken, nil)
		houstonMock.On("ListWorkspaces", nil).Return([]houston.Workspace{{ID: "test-workspace-id"}}, nil).Once()
		houstonMock.On("GetAppConfig", mock.Anything).Return(&houston.AppConfig{Flags: houston.FeatureFlags{BYORegistryEnabled: false}}, nil)

		mockRegistryHandler := new(mocks.RegistryHandler)
		registryHandlerInit = func(registry string) (airflow.RegistryHandler, error) {
			mockRegistryHandler.On("Login", mock.Anything, mock.Anything).Return(errMockRegistry).Once()
			return mockRegistryHandler, nil
		}

		out := &bytes.Buffer{}
		if s.NoError(Login("test.astro.io", false, "test", "test", "", "0.30.0", houstonMock, out)) {
			return
		}
		if gotOut := out.String(); !testUtil.StringContains([]string{"test.astro.io", "Failed to authenticate to the registry"}, gotOut) {
			s.Fail("Login() = %v, want %v", gotOut, []string{"test.astro.io", "Failed to authenticate to the registry"})
		}
		houstonMock.AssertExpectations(s.T())
	})
}

func (s *Suite) TestLogout() {
	fs := afero.NewMemMapFs()
	configYaml := testUtil.NewTestConfig("localhost")
	afero.WriteFile(fs, config.HomeConfigFile, configYaml, 0o777)
	config.InitConfig(fs)

	type args struct {
		domain string
	}
	tests := []struct {
		name string
		args args
	}{
		{
			name: "logout domain, not present in contexts",
			args: args{domain: "test.astro.io"},
		},
		{
			name: "logout localhost",
			args: args{domain: "localhost"},
		},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			Logout(tt.args.domain, io.Discard)
		})
	}
}

type bffLogoutRequest struct{ method, path, authorization, origin, savedToken string }

type fakeBFFLogout struct {
	status   int
	redirect bool
	hang     bool
	release  chan struct{}

	mu       sync.Mutex
	requests []bffLogoutRequest
}

func (f *fakeBFFLogout) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	saved, _ := context.GetContext("localhost")
	f.mu.Lock()
	f.requests = append(f.requests, bffLogoutRequest{r.Method, r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Origin"), saved.Token})
	f.mu.Unlock()
	if f.redirect && r.URL.Path == bffLogoutPath {
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
		return
	}
	if f.hang {
		select {
		case <-f.release:
		case <-time.After(time.Second):
		}
	}
	w.WriteHeader(f.status)
	if f.status >= http.StatusBadRequest {
		_, _ = w.Write([]byte("unexpected error body"))
	}
}

func (f *fakeBFFLogout) recorded() []bffLogoutRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.requests)
}

func (s *Suite) TestLogoutRevokesBFFSession() {
	tests := []struct {
		name         string
		token        string
		status       int
		hang         bool
		redirect     bool
		unreachable  bool
		wantRequests int
		wantWarning  bool
	}{
		{name: "auth proxy token is revoked", token: "apcc_session", status: http.StatusNoContent, wantRequests: 1},
		{name: "Houston JWT is cleared with no request", token: "eyJhbGciOiJIUzI1NiJ9.e30.sig", status: http.StatusNoContent},
		{name: "service account key is cleared with no request", token: "0123456789abcdef", status: http.StatusNoContent},
		{name: "revoke that fails warns", token: "apcc_session", status: http.StatusServiceUnavailable, wantRequests: 1, wantWarning: true},
		{name: "success other than 204 warns", token: "apcc_session", status: http.StatusOK, wantRequests: 1, wantWarning: true},
		{name: "redirect is not followed and warns", token: "apcc_session", status: http.StatusNoContent, redirect: true, wantRequests: 1, wantWarning: true},
		{name: "unreachable host warns", token: "apcc_session", unreachable: true, wantWarning: true},
		{name: "host that never answers times out and warns", token: "apcc_session", status: http.StatusNoContent, hang: true, wantWarning: true},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			fs := afero.NewMemMapFs()
			afero.WriteFile(fs, config.HomeConfigFile, testUtil.NewTestConfig("localhost"), 0o777)
			config.InitConfig(fs)

			bff := &fakeBFFLogout{status: tt.status, redirect: tt.redirect, hang: tt.hang, release: make(chan struct{})}
			server := httptest.NewServer(bff)
			defer server.Close()
			defer close(bff.release)
			s.NoError(config.CFG.LocalHouston.SetHomeString(server.URL + "/v1"))
			if tt.unreachable {
				server.Close()
			}

			if tt.hang {
				origTimeout := bffLogoutTimeout
				bffLogoutTimeout = 100 * time.Millisecond
				defer func() { bffLogoutTimeout = origTimeout }()
			}

			c, err := context.GetContext("localhost")
			s.NoError(err)
			s.NoError(c.SetContextKey("token", tt.token))

			out := &bytes.Buffer{}
			Logout("localhost", out)

			requests := bff.recorded()
			// The client can time out before a stalled server records the request, so the count only holds when the server answers.
			if !tt.hang {
				s.Len(requests, tt.wantRequests)
			}
			for _, r := range requests {
				s.Equal(bffLogoutRequest{http.MethodPost, "/bff/logout", "Bearer " + tt.token, "", ""}, r)
			}
			if tt.wantWarning {
				s.Contains(out.String(), "Warning: could not confirm the session ended on the server")
				s.NotContains(out.String(), "unexpected error body")
			} else {
				s.Empty(out.String())
			}
			c, err = context.GetContext("localhost")
			s.NoError(err)
			s.Empty(c.Token)
		})
	}
}

func (s *Suite) TestLogoutRevokesBFFSessionWhenConfigIsReadOnly() {
	fs := afero.NewMemMapFs()
	afero.WriteFile(fs, config.HomeConfigFile, testUtil.NewTestConfig("localhost"), 0o777)
	config.InitConfig(fs)

	var mu sync.Mutex
	var gotAuth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotAuth = r.Header.Get("Authorization")
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	s.NoError(config.CFG.LocalHouston.SetHomeString(server.URL + "/v1"))

	c, err := context.GetContext("localhost")
	s.NoError(err)
	s.NoError(c.SetContextKey("token", "apcc_session"))

	config.InitConfig(afero.NewReadOnlyFs(fs))

	out := &bytes.Buffer{}
	Logout("localhost", out)

	mu.Lock()
	defer mu.Unlock()
	s.Equal("Bearer apcc_session", gotAuth)
	s.Contains(out.String(), "Failed to clear token:")
}

func (s *Suite) TestCheckClusterDomain() {
	fs := afero.NewMemMapFs()
	configYaml := testUtil.NewTestConfig("localhost")
	afero.WriteFile(fs, config.HomeConfigFile, configYaml, 0o777)
	config.InitConfig(fs)

	type args struct {
		domain string
	}
	tests := []struct {
		name         string
		args         args
		errAssertion assert.ErrorAssertionFunc
	}{
		{
			name:         "new domain, not present in existing domains",
			args:         args{domain: "test.astro.io"},
			errAssertion: assert.NoError,
		},
		{
			name:         "switch to existing domain",
			args:         args{domain: "localhost"},
			errAssertion: assert.NoError,
		},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			tt.errAssertion(s.T(), checkClusterDomain(tt.args.domain))
		})
	}
}

func (s *Suite) TestGetAuthTokenSuccess() {
	fs := afero.NewMemMapFs()
	configYaml := testUtil.NewTestConfig("software")
	afero.WriteFile(fs, config.HomeConfigFile, configYaml, 0o777)
	config.InitConfig(fs)

	houstonMock := new(houstonMocks.ClientInterface)
	houstonMock.On("AuthenticateWithBasicAuth", mock.Anything).Return(mockToken, nil)

	type args struct {
		username   string
		password   string
		authConfig *houston.AuthConfig
		ctx        *config.Context
	}
	tests := []struct {
		name         string
		args         args
		want         string
		errAssertion assert.ErrorAssertionFunc
	}{
		{
			name:         "basic test with user & pass",
			args:         args{username: "test", password: "test", authConfig: &houston.AuthConfig{LocalEnabled: true}, ctx: &config.Context{Domain: "localhost"}},
			want:         mockToken,
			errAssertion: assert.NoError,
		},
		{
			name:         "basic test with oauth token",
			args:         args{username: "", password: "", authConfig: &houston.AuthConfig{LocalEnabled: true, AuthProviders: []houston.AuthProvider{{Name: "oAuth-test-provider"}}}, ctx: &config.Context{Domain: "localhost"}},
			want:         "",
			errAssertion: assert.NoError,
		},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			got, err := getAuthToken(tt.args.username, tt.args.password, tt.args.authConfig, tt.args.ctx, houstonMock)
			if !tt.errAssertion(s.T(), err) {
				return
			}
			if got != tt.want {
				s.Fail("getAuthToken() = %v, want %v", got, tt.want)
			}
		})
	}

	houstonMock.AssertExpectations(s.T())
}

func (s *Suite) TestGetAuthTokenFailure() {
	fs := afero.NewMemMapFs()
	configYaml := testUtil.NewTestConfig("software")
	afero.WriteFile(fs, config.HomeConfigFile, configYaml, 0o777)
	config.InitConfig(fs)

	got, err := getAuthToken("", "", &houston.AuthConfig{LocalEnabled: true}, &config.Context{Domain: "localhost"}, nil)
	if !s.ErrorIs(err, errOAuthDisabled) {
		return
	}
	s.Equal(got, "")

	houstonMock := new(houstonMocks.ClientInterface)
	houstonMock.On("AuthenticateWithBasicAuth", mock.Anything).Return("", errMockRegistry)

	_, err = getAuthToken("test", "test", &houston.AuthConfig{LocalEnabled: true}, &config.Context{Domain: "localhost"}, houstonMock)
	if !s.ErrorIs(err, errMockRegistry) {
		return
	}
	houstonMock.AssertExpectations(s.T())
}
