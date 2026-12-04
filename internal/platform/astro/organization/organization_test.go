package organization

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/suite"

	"github.com/astronomer/astro-cli/config"
	"github.com/astronomer/astro-cli/internal/platform/astro/clients/astrov1"
	astrov1_mocks "github.com/astronomer/astro-cli/internal/platform/astro/clients/astrov1/mocks"
	testUtil "github.com/astronomer/astro-cli/pkg/testing"
)

type Suite struct {
	suite.Suite
}

func TestOrganization(t *testing.T) {
	suite.Run(t, new(Suite))
}

var (
	mockOrganizationProduct = astrov1.OrganizationProductHYBRID
	mockOKResponse          = astrov1.ListOrganizationsResponse{
		HTTPResponse: &http.Response{
			StatusCode: 200,
		},
		JSON200: &astrov1.OrganizationsPaginated{
			Organizations: []astrov1.Organization{
				{Id: "org1", Name: "org1", Product: &mockOrganizationProduct},
				{Id: "org2", Name: "org2", Product: &mockOrganizationProduct},
			},
			TotalCount: 2,
			Limit:      100,
			Offset:     0,
		},
	}
	// Raw NDJSON, as delivered by the v1 endpoint after the HTTP transport
	// transparently decompresses the Content-Encoding: gzip response body.
	auditLogsBody          = []byte("{\"event\":\"one\"}\n{\"event\":\"two\"}\n")
	mockOKAuditLogResponse = astrov1.GetOrganizationAuditLogsResponse{
		HTTPResponse: &http.Response{
			StatusCode: 200,
		},
		Body: auditLogsBody,
	}
	errorAuditLogsBody, _ = json.Marshal(astrov1.Error{
		Message: "failed to fetch organizations audit logs",
	})
	mockOKAuditLogResponseError = astrov1.GetOrganizationAuditLogsResponse{
		HTTPResponse: &http.Response{
			StatusCode: 500,
		},
		Body: errorAuditLogsBody,
	}
	errorBody, _ = json.Marshal(astrov1.Error{
		Message: "failed to fetch organizations",
	})
	mockErrorResponse = astrov1.ListOrganizationsResponse{
		HTTPResponse: &http.Response{
			StatusCode: 500,
		},
		Body:    errorBody,
		JSON200: nil,
	}
	errNetwork = errors.New("network error")
)

func (s *Suite) TestListData() {
	testUtil.InitTestConfig(testUtil.LocalPlatform)

	s.Run("returns structured organization data", func() {
		mockClient := new(astrov1_mocks.ClientWithResponsesInterface)
		mockClient.On("ListOrganizationsWithResponse", mock.Anything, mock.Anything).Return(&mockOKResponse, nil).Once()

		data, err := ListData(context.Background(), mockClient, 0)
		s.NoError(err)
		s.Len(data.Organizations, 2)
		s.Equal("org1", data.Organizations[0].Name)
		s.Equal("org1", data.Organizations[0].ID)
		s.Equal("org2", data.Organizations[1].Name)
		mockClient.AssertExpectations(s.T())
	})

	s.Run("returns error on network failure", func() {
		mockClient := new(astrov1_mocks.ClientWithResponsesInterface)
		mockClient.On("ListOrganizationsWithResponse", mock.Anything, mock.Anything).Return(nil, errNetwork).Once()

		_, err := ListData(context.Background(), mockClient, 0)
		s.Error(err)
		s.Contains(err.Error(), "cannot connect to Astronomer")
		mockClient.AssertExpectations(s.T())
	})

	s.Run("an interrupt is returned as it is, not as a failure to connect", func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := ListData(ctx, new(astrov1_mocks.ClientWithResponsesInterface), 0)
		s.ErrorIs(err, context.Canceled)
		s.NotContains(err.Error(), "cannot connect")
	})
}

func (s *Suite) TestListWithFormat() {
	testUtil.InitTestConfig(testUtil.LocalPlatform)

	s.Run("json output", func() {
		mockClient := new(astrov1_mocks.ClientWithResponsesInterface)
		mockClient.On("ListOrganizationsWithResponse", mock.Anything, mock.Anything).Return(&mockOKResponse, nil).Once()

		buf := new(bytes.Buffer)
		err := ListWithFormat(context.Background(), mockClient, 0, testUtil.Renderer{JSON: true, Out: buf})
		s.NoError(err)

		var result OrganizationList
		s.NoError(json.Unmarshal(buf.Bytes(), &result))
		s.Len(result.Organizations, 2)
		s.Equal("org1", result.Organizations[0].Name)
		mockClient.AssertExpectations(s.T())
	})

	s.Run("text output", func() {
		mockClient := new(astrov1_mocks.ClientWithResponsesInterface)
		mockClient.On("ListOrganizationsWithResponse", mock.Anything, mock.Anything).Return(&mockOKResponse, nil).Once()

		buf := new(bytes.Buffer)
		err := ListWithFormat(context.Background(), mockClient, 0, testUtil.Renderer{Out: buf})
		s.NoError(err)
		s.Contains(buf.String(), "org1")
		mockClient.AssertExpectations(s.T())
	})
}

// orgOffsetIs matches ListOrganizationsParams whose Offset equals want.
func orgOffsetIs(want int) any {
	return mock.MatchedBy(func(p *astrov1.ListOrganizationsParams) bool {
		return p != nil && p.Offset != nil && *p.Offset == want
	})
}

func (s *Suite) TestListOrganizations() {
	testUtil.InitTestConfig(testUtil.LocalPlatform)

	s.Run("paginates across pages advancing the offset", func() {
		page1 := astrov1.ListOrganizationsResponse{
			HTTPResponse: &http.Response{StatusCode: 200},
			JSON200: &astrov1.OrganizationsPaginated{
				Organizations: []astrov1.Organization{{Id: "org1", Name: "org1", Product: &mockOrganizationProduct}},
				TotalCount:    2,
				Limit:         100,
				Offset:        0,
			},
		}
		page2 := astrov1.ListOrganizationsResponse{
			HTTPResponse: &http.Response{StatusCode: 200},
			JSON200: &astrov1.OrganizationsPaginated{
				Organizations: []astrov1.Organization{{Id: "org2", Name: "org2", Product: &mockOrganizationProduct}},
				TotalCount:    2,
				Limit:         100,
				Offset:        1,
			},
		}
		mockClient := new(astrov1_mocks.ClientWithResponsesInterface)
		mockClient.On("ListOrganizationsWithResponse", mock.Anything, orgOffsetIs(0)).Return(&page1, nil).Once()
		mockClient.On("ListOrganizationsWithResponse", mock.Anything, orgOffsetIs(1)).Return(&page2, nil).Once()

		orgs, err := ListOrganizations(mockClient)
		s.NoError(err)
		s.Len(orgs, 2)
		s.Equal("org1", orgs[0].Id)
		s.Equal("org2", orgs[1].Id)
		mockClient.AssertExpectations(s.T())
	})

	s.Run("returns error on failure", func() {
		mockClient := new(astrov1_mocks.ClientWithResponsesInterface)
		mockClient.On("ListOrganizationsWithResponse", mock.Anything, mock.Anything).Return(nil, errNetwork).Once()

		_, err := ListOrganizations(mockClient)
		s.ErrorIs(err, errNetwork)
		mockClient.AssertExpectations(s.T())
	})
}

func (s *Suite) TestGetOrganizationSelection() {
	// initialize empty config
	testUtil.InitTestConfig(testUtil.LocalPlatform)
	s.Run("get organiation selection success", func() {
		mockClient := new(astrov1_mocks.ClientWithResponsesInterface)
		mockV1Client := new(astrov1_mocks.ClientWithResponsesInterface)
		mockV1Client.On("ListOrganizationsWithResponse", mock.Anything, mock.Anything).Return(&mockOKResponse, nil).Once()

		// mock os.Stdin
		input := []byte("1")
		r, w, err := os.Pipe()
		s.Require().NoError(err)
		_, err = w.Write(input)
		s.NoError(err)
		w.Close()
		stdin := os.Stdin
		// Restore stdin right after the test.
		defer func() { os.Stdin = stdin }()
		os.Stdin = r

		buf := new(bytes.Buffer)
		_, err = getOrganizationSelection(buf, mockV1Client)
		s.NoError(err)
		mockClient.AssertExpectations(s.T())
		mockV1Client.AssertExpectations(s.T())
	})

	s.Run("get organization selection list error", func() {
		mockClient := new(astrov1_mocks.ClientWithResponsesInterface)
		mockClient.On("ListOrganizationsWithResponse", mock.Anything, mock.Anything).Return(&mockErrorResponse, nil).Once()

		buf := new(bytes.Buffer)
		_, err := getOrganizationSelection(buf, mockClient)
		s.Contains(err.Error(), "failed to fetch organizations")
		mockClient.AssertExpectations(s.T())
	})

	s.Run("get organization selection select error", func() {
		mockClient := new(astrov1_mocks.ClientWithResponsesInterface)
		mockClient.On("ListOrganizationsWithResponse", mock.Anything, mock.Anything).Return(&mockOKResponse, nil).Once()

		// mock os.Stdin
		input := []byte("3")
		r, w, err := os.Pipe()
		s.Require().NoError(err)
		_, err = w.Write(input)
		s.NoError(err)
		w.Close()
		stdin := os.Stdin
		// Restore stdin right after the test.
		defer func() { os.Stdin = stdin }()
		os.Stdin = r

		buf := new(bytes.Buffer)
		_, err = getOrganizationSelection(buf, mockClient)
		s.ErrorIs(err, errInvalidOrganizationKey)
		mockClient.AssertExpectations(s.T())
	})
}

func (s *Suite) TestSwitch() {
	// initialize empty config
	testUtil.InitTestConfig(testUtil.LocalPlatform)
	s.Run("successful switch with name", func() {
		mockV1Client := new(astrov1_mocks.ClientWithResponsesInterface)
		mockV1Client.On("ListOrganizationsWithResponse", mock.Anything, mock.Anything).Return(&mockOKResponse, nil).Once()
		CheckUserSession = func(c *config.Context, astroV1Client astrov1.APIClient, out io.Writer) error {
			return nil
		}
		buf := new(bytes.Buffer)
		sw, err := Switch(context.Background(), "org1", mockV1Client, buf)
		s.NoError(err)
		s.Equal(&Switched{Organization: OrganizationInfo{Name: "org1", ID: "org1", IsCurrent: true}, Changed: true}, sw)
		s.Empty(buf.String(), "the command says it switched")
		mockV1Client.AssertExpectations(s.T())
		mockV1Client.AssertExpectations(s.T())
	})

	s.Run("switching to a current organization", func() {
		mockV1Client := new(astrov1_mocks.ClientWithResponsesInterface)
		mockV1Client.On("ListOrganizationsWithResponse", mock.Anything, mock.Anything).Return(&mockOKResponse, nil).Once()

		buf := new(bytes.Buffer)
		sw, err := Switch(context.Background(), "org1", mockV1Client, buf)
		s.NoError(err)
		s.Equal(&Switched{Organization: OrganizationInfo{Name: "org1", ID: "org1", IsCurrent: true}}, sw, "no switch")
		s.Empty(buf.String())
		mockV1Client.AssertExpectations(s.T())
		mockV1Client.AssertExpectations(s.T())
	})

	s.Run("successful switch without name", func() {
		mockV1Client := new(astrov1_mocks.ClientWithResponsesInterface)
		mockV1Client.On("ListOrganizationsWithResponse", mock.Anything, mock.Anything).Return(&mockOKResponse, nil).Once()
		CheckUserSession = func(c *config.Context, astroV1Client astrov1.APIClient, out io.Writer) error {
			return nil
		}
		// mock os.Stdin
		input := []byte("2")
		r, w, err := os.Pipe()
		s.Require().NoError(err)
		_, err = w.Write(input)
		s.NoError(err)
		w.Close()
		stdin := os.Stdin
		// Restore stdin right after the test.
		defer func() { os.Stdin = stdin }()
		os.Stdin = r
		buf := new(bytes.Buffer)
		_, err = Switch(context.Background(), "", mockV1Client, buf)
		s.NoError(err)
		mockV1Client.AssertExpectations(s.T())
		mockV1Client.AssertExpectations(s.T())
	})

	s.Run("failed switch wrong name", func() {
		mockV1Client := new(astrov1_mocks.ClientWithResponsesInterface)
		mockV1Client.On("ListOrganizationsWithResponse", mock.Anything, mock.Anything).Return(&mockOKResponse, nil).Once()
		CheckUserSession = func(c *config.Context, astroV1Client astrov1.APIClient, out io.Writer) error {
			return nil
		}
		buf := new(bytes.Buffer)
		_, err := Switch(context.Background(), "name-wrong", mockV1Client, buf)
		s.ErrorIs(err, errInvalidOrganizationName)
		mockV1Client.AssertExpectations(s.T())
		mockV1Client.AssertExpectations(s.T())
	})

	s.Run("failed switch bad selection", func() {
		mockV1Client := new(astrov1_mocks.ClientWithResponsesInterface)
		mockV1Client.On("ListOrganizationsWithResponse", mock.Anything, mock.Anything).Return(&mockOKResponse, nil).Once()
		CheckUserSession = func(c *config.Context, astroV1Client astrov1.APIClient, out io.Writer) error {
			return nil
		}
		// mock os.Stdin
		input := []byte("3")
		r, w, err := os.Pipe()
		s.Require().NoError(err)
		_, err = w.Write(input)
		s.NoError(err)
		w.Close()
		stdin := os.Stdin
		// Restore stdin right after the test.
		defer func() { os.Stdin = stdin }()
		os.Stdin = r
		buf := new(bytes.Buffer)
		_, err = Switch(context.Background(), "", mockV1Client, buf)
		s.ErrorIs(err, errInvalidOrganizationKey)
		mockV1Client.AssertExpectations(s.T())
		mockV1Client.AssertExpectations(s.T())
	})

	s.Run("successful switch with name and set default product", func() {
		oneOrgResponse := astrov1.ListOrganizationsResponse{
			HTTPResponse: &http.Response{
				StatusCode: 200,
			},
			JSON200: &astrov1.OrganizationsPaginated{
				Organizations: []astrov1.Organization{
					{Id: "org1", Name: "org1"},
				},
				TotalCount: 1,
				Limit:      100,
				Offset:     0,
			},
		}
		mockV1Client := new(astrov1_mocks.ClientWithResponsesInterface)
		mockV1Client.On("ListOrganizationsWithResponse", mock.Anything, mock.Anything).Return(&oneOrgResponse, nil).Once()
		CheckUserSession = func(c *config.Context, astroV1Client astrov1.APIClient, out io.Writer) error {
			return nil
		}
		buf := new(bytes.Buffer)
		sw, err := Switch(context.Background(), "org1", mockV1Client, buf)
		s.NoError(err)
		s.True(sw.Changed)
		mockV1Client.AssertExpectations(s.T())
		mockV1Client.AssertExpectations(s.T())
	})

	s.Run("successful switch with CUID calls GetOrganization directly", func() {
		testCUID := "clh1rai0g000008l50d5hahbc"
		mockV1Client := new(astrov1_mocks.ClientWithResponsesInterface)
		// Only GetOrganization should be called — no ListOrganizations
		mockV1Client.On("GetOrganizationWithResponse", mock.Anything, testCUID, mock.Anything).Return(&astrov1.GetOrganizationResponse{
			HTTPResponse: &http.Response{StatusCode: 200},
			JSON200:      &astrov1.Organization{Id: testCUID, Name: "org3", Product: &mockOrganizationProduct},
		}, nil).Once()
		CheckUserSession = func(c *config.Context, astroV1Client astrov1.APIClient, out io.Writer) error {
			return nil
		}
		buf := new(bytes.Buffer)
		sw, err := Switch(context.Background(), testCUID, mockV1Client, buf)
		s.NoError(err)
		s.Equal(OrganizationInfo{Name: "org3", ID: testCUID, IsCurrent: true}, sw.Organization)
		mockV1Client.AssertExpectations(s.T())
		mockV1Client.AssertExpectations(s.T())
	})

	s.Run("switch with CUID not found returns error", func() {
		testCUID := "clh1rai0g000008l50d5hahbc"
		mockV1Client := new(astrov1_mocks.ClientWithResponsesInterface)
		errorBody, _ := json.Marshal(astrov1.Error{Message: "organization not found"})
		mockV1Client.On("GetOrganizationWithResponse", mock.Anything, testCUID, mock.Anything).Return(&astrov1.GetOrganizationResponse{
			HTTPResponse: &http.Response{StatusCode: 404},
			Body:         errorBody,
		}, nil).Once()
		buf := new(bytes.Buffer)
		_, err := Switch(context.Background(), testCUID, mockV1Client, buf)
		s.Error(err)
		s.Contains(err.Error(), "organization not found")
		mockV1Client.AssertExpectations(s.T())
		mockV1Client.AssertExpectations(s.T())
	})

	s.Run("switch with name paginates across pages", func() {
		page1Response := astrov1.ListOrganizationsResponse{
			HTTPResponse: &http.Response{StatusCode: 200},
			JSON200: &astrov1.OrganizationsPaginated{
				Organizations: []astrov1.Organization{
					{Id: "org1", Name: "org1", Product: &mockOrganizationProduct},
				},
				TotalCount: 200,
				Limit:      100,
				Offset:     0,
			},
		}
		page2Response := astrov1.ListOrganizationsResponse{
			HTTPResponse: &http.Response{StatusCode: 200},
			JSON200: &astrov1.OrganizationsPaginated{
				Organizations: []astrov1.Organization{
					{Id: "org-target", Name: "target-org", Product: &mockOrganizationProduct},
				},
				TotalCount: 200,
				Limit:      100,
				Offset:     100,
			},
		}
		mockV1Client := new(astrov1_mocks.ClientWithResponsesInterface)
		// First call returns page 1 (offset 0), second call returns page 2 (offset 100)
		mockV1Client.On("ListOrganizationsWithResponse", mock.Anything, mock.Anything).Return(&page1Response, nil).Once()
		mockV1Client.On("ListOrganizationsWithResponse", mock.Anything, mock.Anything).Return(&page2Response, nil).Once()
		CheckUserSession = func(c *config.Context, astroV1Client astrov1.APIClient, out io.Writer) error {
			return nil
		}
		buf := new(bytes.Buffer)
		sw, err := Switch(context.Background(), "target-org", mockV1Client, buf)
		s.NoError(err)
		s.Equal("org-target", sw.Organization.ID)
		mockV1Client.AssertExpectations(s.T())
		mockV1Client.AssertExpectations(s.T())
	})
}

func (s *Suite) TestSwitchWithContextSurfacesCredentialWriteError() {
	// A context with no domain makes every context write fail. That failure
	// must reach the caller instead of being dropped on the floor.
	testUtil.InitTestConfig(testUtil.ErrorReturningContext)
	targetOrg := &astrov1.Organization{Id: "test-org-id"}
	buf := new(bytes.Buffer)
	err := SwitchWithContext("localhost", targetOrg, new(astrov1_mocks.ClientWithResponsesInterface), buf)
	s.ErrorIs(err, config.ErrCtxConfigErr)
	s.Empty(buf.String())
}

func (s *Suite) TestSwitchWithContextKeepsAPITokenOnItsOwnHost() {
	testUtil.InitTestConfig(testUtil.LocalPlatform)
	for _, host := range []string{"pr1111.astronomer-dev.io", "pr2222.astronomer-dev.io"} {
		s.Require().NoError((&config.Context{Domain: host}).SetContext())
		s.Require().NoError((&config.Context{Domain: host}).SetAuthTenant("https://auth.example.com/", "client-id"))
	}
	sibling := config.Context{Domain: "pr2222.astronomer-dev.io"}
	s.Require().NoError(sibling.SetSharedContextKey("token", "Bearer shared"))
	s.Require().NoError((&config.Context{Domain: "pr1111.astronomer-dev.io"}).SwitchContext())
	current := config.Context{Domain: "pr1111.astronomer-dev.io"}
	s.Require().NoError(current.SetContextKey("token", "Bearer api-token"))
	CheckUserSession = func(c *config.Context, astroV1Client astrov1.APIClient, out io.Writer) error {
		return nil
	}

	s.Require().NoError(SwitchWithContext("pr1111.astronomer-dev.io", &astrov1.Organization{Id: "org1"}, new(astrov1_mocks.ClientWithResponsesInterface), io.Discard))

	sibling, err := sibling.GetContext()
	s.NoError(err)
	s.Equal("Bearer shared", sibling.Token)
	current, err = current.GetContext()
	s.NoError(err)
	s.Equal("Bearer api-token", current.Token)
}

func (s *Suite) TestIsOrgHosted() {
	// initialize empty config
	testUtil.InitTestConfig(testUtil.LocalPlatform)
	s.Run("org product is hosted", func() {
		ctx := config.Context{Domain: "localhost"}
		ctx.SetOrganizationContext("org1", "HOSTED")

		isHosted := IsOrgHosted()
		s.Equal(isHosted, true)
	})

	s.Run("org product is hybrid", func() {
		ctx := config.Context{Domain: "localhost"}
		ctx.SetOrganizationContext("org1", "HYBRID")

		isHosted := IsOrgHosted()
		s.Equal(isHosted, false)
	})
}

// The default export name stays a file in the working directory whatever the
// Organization is called: separators in the name become dashes.
func TestExportFileStemNamesAFileHere(t *testing.T) {
	for name, want := range map[string]string{
		"Org 1":            "org1",
		"acme.io":          "acme.io",
		"../../etc/passwd": "..-..-etc-passwd",
		`..\..\Windows\x`:  "..-..-windows-x",
		"C:evil":           "c-evil",
	} {
		got := exportFileStem(name)
		if got != want {
			t.Errorf("exportFileStem(%q) = %q, want %q", name, got, want)
		}
		if filepath.Base(got+"-logs.ndjson.gz") != got+"-logs.ndjson.gz" {
			t.Errorf("exportFileStem(%q) = %q still names a path", name, got)
		}
	}
}

func (s *Suite) TestExportAuditLogs() {
	// initialize empty config
	testUtil.InitTestConfig(testUtil.LocalPlatform)
	// An export naming no file writes one into the working directory.
	s.T().Chdir(s.T().TempDir())
	s.Run("export audit logs success", func() {
		mockV1Client := new(astrov1_mocks.ClientWithResponsesInterface)
		mockV1Client.On("ListOrganizationsWithResponse", mock.Anything, mock.Anything).Return(&mockOKResponse, nil).Once()
		mockV1Client.On("GetOrganizationAuditLogsWithResponse", mock.Anything, mock.Anything, mock.Anything).Return(&mockOKAuditLogResponse, nil).Once()
		_, err := ExportAuditLogs(mockV1Client, "", "", 1)
		s.NoError(err)
		mockV1Client.AssertExpectations(s.T())
	})
	s.Run("export audit logs and select org success", func() {
		mockV1Client := new(astrov1_mocks.ClientWithResponsesInterface)
		mockV1Client.On("ListOrganizationsWithResponse", mock.Anything, mock.Anything).Return(&mockOKResponse, nil).Once()
		// A second before midnight: the date is the clock's, whenever the
		// export finishes.
		asOf := time.Date(2025, 12, 31, 23, 59, 59, 0, time.Local)
		defer func(orig func() time.Time) { auditLogsClock = orig }(auditLogsClock)
		auditLogsClock = func() time.Time { return asOf }
		startsThreeDaysBefore := mock.MatchedBy(func(p *astrov1.GetOrganizationAuditLogsParams) bool {
			return p.StartDate != nil && p.StartDate.Equal(asOf.AddDate(0, 0, -3))
		})
		mockV1Client.On("GetOrganizationAuditLogsWithResponse", mock.Anything, mock.Anything, startsThreeDaysBefore).Return(&mockOKAuditLogResponse, nil).Once()
		export, err := ExportAuditLogs(mockV1Client, "org1", "", 3)
		s.NoError(err)
		// The file it named for the Organization, the days and the date, and
		// wrote.
		s.Equal("org1-logs-3-days-20251231.ndjson.gz", export.OutputFile)
		s.Equal(3, export.Days)
		info, err := os.Stat(export.OutputFile)
		s.NoError(err)
		s.Equal(int(info.Size()), export.Bytes)
		if runtime.GOOS != "windows" {
			s.Equal(os.FileMode(0o600), info.Mode().Perm(), "an export is readable by its owner only")
		}
		mockV1Client.AssertExpectations(s.T())
	})
	// The name the CLI makes up is written as a new file: a symlink already
	// sitting at it (a project's, in the working directory) is replaced, and
	// the file it points at keeps its content.
	s.Run("default name replaces a symlink instead of writing through it", func() {
		mockV1Client := new(astrov1_mocks.ClientWithResponsesInterface)
		mockV1Client.On("ListOrganizationsWithResponse", mock.Anything, mock.Anything).Return(&mockOKResponse, nil).Once()
		asOf := time.Date(2025, 12, 31, 12, 0, 0, 0, time.Local)
		defer func(orig func() time.Time) { auditLogsClock = orig }(auditLogsClock)
		auditLogsClock = func() time.Time { return asOf }
		mockV1Client.On("GetOrganizationAuditLogsWithResponse", mock.Anything, mock.Anything, mock.Anything).Return(&mockOKAuditLogResponse, nil).Once()
		outside := filepath.Join(s.T().TempDir(), "precious")
		s.Require().NoError(os.WriteFile(outside, []byte("keep me"), 0o600))
		name := "org1-logs-2-days-20251231.ndjson.gz"
		if err := os.Symlink(outside, name); err != nil {
			s.T().Skipf("cannot create a symlink here: %v", err)
		}
		defer os.Remove(name)

		export, err := ExportAuditLogs(mockV1Client, "org1", "", 2)
		s.Require().NoError(err)
		s.Equal(name, export.OutputFile)
		got, err := os.ReadFile(outside)
		s.Require().NoError(err)
		s.Equal("keep me", string(got), "the symlink's target was overwritten")
		info, err := os.Lstat(name)
		s.Require().NoError(err)
		s.True(info.Mode().IsRegular(), "the export is a file of its own, not a link")
		mockV1Client.AssertExpectations(s.T())
	})
	s.Run("exported file is valid gzip of the raw NDJSON body", func() {
		mockV1Client := new(astrov1_mocks.ClientWithResponsesInterface)
		mockV1Client.On("ListOrganizationsWithResponse", mock.Anything, mock.Anything).Return(&mockOKResponse, nil).Once()
		mockV1Client.On("GetOrganizationAuditLogsWithResponse", mock.Anything, mock.Anything, mock.Anything).Return(&mockOKAuditLogResponse, nil).Once()

		filePath := s.T().TempDir() + "/audit-logs.ndjson.gz"
		export, err := ExportAuditLogs(mockV1Client, "org1", filePath, 1)
		s.NoError(err)

		written, err := os.ReadFile(filePath)
		s.NoError(err)
		s.Equal(&AuditLogExport{OutputFile: filePath, OrganizationID: "org1", Days: 1, Bytes: len(written)}, export)
		if runtime.GOOS != "windows" {
			info, err := os.Stat(filePath)
			s.Require().NoError(err)
			s.Equal(os.FileMode(0o600), info.Mode().Perm(), "a new --output-file is readable by its owner only")
		}
		// File must be a real gzip stream, not raw JSON (the AI-978 regression).
		s.Equal(byte(0x1f), written[0])
		s.Equal(byte(0x8b), written[1])

		zr, err := gzip.NewReader(bytes.NewReader(written))
		s.NoError(err)
		decompressed, err := io.ReadAll(zr)
		s.NoError(err)
		s.Equal(auditLogsBody, decompressed)
		mockV1Client.AssertExpectations(s.T())
	})
	s.Run("an existing --output-file is replaced whole and keeps its mode", func() {
		if runtime.GOOS == "windows" {
			s.T().Skip("file modes are not meaningful on Windows")
		}
		mockV1Client := new(astrov1_mocks.ClientWithResponsesInterface)
		mockV1Client.On("ListOrganizationsWithResponse", mock.Anything, mock.Anything).Return(&mockOKResponse, nil).Once()
		mockV1Client.On("GetOrganizationAuditLogsWithResponse", mock.Anything, mock.Anything, mock.Anything).Return(&mockOKAuditLogResponse, nil).Once()

		filePath := s.T().TempDir() + "/audit-logs.ndjson.gz"
		s.Require().NoError(os.WriteFile(filePath, bytes.Repeat([]byte("old"), 10000), 0o640))
		_, err := ExportAuditLogs(mockV1Client, "org1", filePath, 1)
		s.Require().NoError(err)

		info, err := os.Stat(filePath)
		s.Require().NoError(err)
		s.Equal(os.FileMode(0o640), info.Mode().Perm(), "the owner's mode on an existing file stands")
		written, err := os.ReadFile(filePath)
		s.Require().NoError(err)
		s.Equal(byte(0x1f), written[0], "nothing of the old content is left")
		entries, err := os.ReadDir(filepath.Dir(filePath))
		s.Require().NoError(err)
		s.Len(entries, 1, "the temp file the write went through is gone")
	})
	s.Run("already-gzipped body is not double-compressed", func() {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		_, err := zw.Write(auditLogsBody)
		s.NoError(err)
		s.NoError(zw.Close())
		alreadyGzipped := buf.Bytes()

		out, err := ensureGzip(alreadyGzipped)
		s.NoError(err)
		s.Equal(alreadyGzipped, out)
	})
	s.Run("export failure", func() {
		mockV1Client := new(astrov1_mocks.ClientWithResponsesInterface)
		mockV1Client.On("ListOrganizationsWithResponse", mock.Anything, mock.Anything).Return(&mockOKResponse, nil).Once()
		mockV1Client.On("GetOrganizationAuditLogsWithResponse", mock.Anything, mock.Anything, mock.Anything).Return(nil, errNetwork).Once()
		_, err := ExportAuditLogs(mockV1Client, "", "", 1)
		s.Contains(err.Error(), "network error")
		mockV1Client.AssertExpectations(s.T())
	})
	s.Run("list failure", func() {
		mockV1Client := new(astrov1_mocks.ClientWithResponsesInterface)
		mockV1Client.On("ListOrganizationsWithResponse", mock.Anything, mock.Anything).Return(nil, errNetwork).Once()
		_, err := ExportAuditLogs(mockV1Client, "org1", "", 1)
		s.Contains(err.Error(), "network error")
		mockV1Client.AssertExpectations(s.T())
	})
	s.Run("organization list error", func() {
		mockV1Client := new(astrov1_mocks.ClientWithResponsesInterface)
		mockV1Client.On("ListOrganizationsWithResponse", mock.Anything, mock.Anything).Return(&mockOKResponse, nil).Once()
		mockV1Client.On("GetOrganizationAuditLogsWithResponse", mock.Anything, mock.Anything, mock.Anything).Return(&mockOKAuditLogResponseError, nil).Once()
		_, err := ExportAuditLogs(mockV1Client, "", "", 1)
		s.Contains(err.Error(), "failed to fetch organizations audit logs")
		mockV1Client.AssertExpectations(s.T())
	})
}
