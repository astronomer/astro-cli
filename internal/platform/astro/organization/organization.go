package organization

import (
	"bytes"
	"compress/gzip"
	http_context "context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/astronomer/astro-cli/config"
	"github.com/astronomer/astro-cli/context"
	"github.com/astronomer/astro-cli/internal/platform/astro/auth"
	astrov1 "github.com/astronomer/astro-cli/internal/platform/astro/clients/astrov1"
	"github.com/astronomer/astro-cli/internal/platform/astro/pagination"
	"github.com/astronomer/astro-cli/pkg/fsatomic"
	"github.com/astronomer/astro-cli/pkg/input"
	"github.com/astronomer/astro-cli/pkg/output"
	"github.com/astronomer/astro-cli/pkg/picker"
	"github.com/astronomer/astro-cli/pkg/util"
)

const (
	AstronomerConnectionErrMsg = "cannot connect to Astronomer; run astro login, then check your network connection and permissions. With an API token, check that your context is correct.\n\nDetails: "
)

var (
	errInvalidOrganizationKey  = errors.New("invalid Organization selection")
	errInvalidOrganizationName = errors.New("invalid Organization name")
	Login                      = auth.Login
	CheckUserSession           = auth.CheckUserSession
	FetchDomainAuthConfig      = auth.FetchDomainAuthConfig
	// auditLogsClock is the time an audit-log export is as of: the date in
	// the file it names and the day its logs start from.
	auditLogsClock = time.Now
)

var organizationTableConfig = output.BuildTableConfig(
	[]output.Column[OrganizationInfo]{
		{Header: "NAME", Value: func(o OrganizationInfo) string { return o.Name }},
		{Header: "ID", Value: func(o OrganizationInfo) string { return o.ID }},
	},
	func(d any) []OrganizationInfo { return d.(*OrganizationList).Organizations },
	output.WithColorRow(func(o OrganizationInfo) bool { return o.IsCurrent }, [2]string{"\033[1;32m", "\033[0m"}),
	output.WithPadding([]int{44, 50}),
)

// organizationPager fetches one page of Organizations at a time for the
// pagination helpers.
//
// Pages are sorted by name, the stable order the API offers, so a limited list
// is the first rows of the full one.
func organizationPager(ctx http_context.Context, astroV1Client astrov1.APIClient, limit int) pagination.FetchPage[astrov1.Organization] {
	sorts := []astrov1.ListOrganizationsParamsSorts{astrov1.ListOrganizationsParamsSortsNameAsc}
	return func(offset int) ([]astrov1.Organization, int, error) {
		pageSize := 100
		if limit > 0 {
			pageSize = min(pageSize, limit-offset)
		}
		params := &astrov1.ListOrganizationsParams{Limit: &pageSize, Offset: &offset, Sorts: &sorts}
		resp, err := astroV1Client.ListOrganizationsWithResponse(pagination.Background(ctx), params)
		if err != nil {
			return nil, 0, err
		}
		if err := astrov1.NormalizeAPIError(resp.HTTPResponse, resp.Body); err != nil {
			return nil, 0, err
		}
		return resp.JSON200.Organizations, resp.JSON200.TotalCount, nil
	}
}

// ListOrganizations returns every Organization the caller has access to, paging
// through the API as needed.
func ListOrganizations(astroV1Client astrov1.APIClient) ([]astrov1.Organization, error) {
	return listOrganizationsUpTo(http_context.Background(), astroV1Client, 0)
}

// listOrganizationsUpTo is ListOrganizations that stops paging after limit
// Organizations (every one when limit is below 1), in name order, and stops
// when ctx is canceled.
func listOrganizationsUpTo(ctx http_context.Context, astroV1Client astrov1.APIClient, limit int) ([]astrov1.Organization, error) {
	return pagination.CollectUpTo(ctx, "organizations", limit, organizationPager(ctx, astroV1Client, limit))
}

func GetOrganization(orgID string, astroV1Client astrov1.APIClient) (*astrov1.Organization, error) {
	resp, err := astroV1Client.GetOrganizationWithResponse(http_context.Background(), orgID, &astrov1.GetOrganizationParams{})
	if err != nil {
		return nil, err
	}
	err = astrov1.NormalizeAPIError(resp.HTTPResponse, resp.Body)
	if err != nil {
		return nil, err
	}
	return resp.JSON200, nil
}

// findOrganizationByName pages through Organizations and returns as soon as it
// finds a name match, so a match on an early page avoids fetching later pages.
func findOrganizationByName(ctx http_context.Context, name string, astroV1Client astrov1.APIClient) (*astrov1.Organization, error) {
	return pagination.Find(ctx, "organizations", organizationPager(ctx, astroV1Client, 0), func(o astrov1.Organization) bool {
		return o.Name == name
	})
}

// ListData returns organization list data for structured output
func ListData(ctx http_context.Context, astroV1Client astrov1.APIClient, limit int) (*OrganizationList, error) {
	c, err := config.GetCurrentContext()
	if err != nil {
		return nil, err
	}
	or, err := listOrganizationsUpTo(ctx, astroV1Client, limit)
	if err != nil {
		// An interrupt is not a failure to connect.
		if pagination.IsInterrupt(err) {
			return nil, err
		}
		return nil, fmt.Errorf(AstronomerConnectionErrMsg+"%w", err)
	}

	result := &OrganizationList{
		Organizations: make([]OrganizationInfo, 0, len(or)),
	}

	for i := range or {
		isCurrent := c.Organization == or[i].Id
		result.Organizations = append(result.Organizations, OrganizationInfo{
			Name:      or[i].Name,
			ID:        or[i].Id,
			IsCurrent: isCurrent,
		})
	}

	return result, nil
}

// ListWithFormat lists organizations with the specified output format
func ListWithFormat(ctx http_context.Context, astroV1Client astrov1.APIClient, limit int, r output.Emitter) error {
	return output.PrintData(
		func() (*OrganizationList, error) { return ListData(ctx, astroV1Client, limit) },
		organizationTableConfig, r,
	)
}

func getOrganizationSelection(out io.Writer, astroV1Client astrov1.APIClient) (*astrov1.Organization, error) {
	// Refused before anything is listed: a run that cannot ask has no use
	// for the list.
	list := picker.List{
		Header:  []string{"NAME", "ID"},
		Ask:     []input.Option{input.About("an Organization"), input.AnsweredBy(NameOrIDAnswer)},
		Invalid: errInvalidOrganizationKey,
	}
	if err := input.MayAsk("\n> ", list.Ask...); err != nil {
		return nil, err
	}

	var c config.Context
	c, err := config.GetCurrentContext()
	if err != nil {
		return nil, err
	}

	or, err := ListOrganizations(astroV1Client)
	if err != nil {
		return nil, err
	}

	for i := range or {
		list.AddRow(c.Organization == or[i].Id, or[i].Name, or[i].Id)
	}
	i, err := list.Pick(out, os.Stdin)
	if err != nil {
		return nil, err
	}
	return &or[i], nil
}

func SwitchWithContext(domain string, targetOrg *astrov1.Organization, astroV1Client astrov1.APIClient, out io.Writer) error {
	c, _ := context.GetCurrentContext() //nolint:errcheck // falls back to the zero context in this shell code

	// reset org context
	orgProduct := "HYBRID"
	if targetOrg.Product != nil {
		orgProduct = fmt.Sprintf("%s", *targetOrg.Product) //nolint:staticcheck // renders the typed Product enum as a plain string
	}
	if err := c.SetOrganizationContext(targetOrg.Id, orgProduct); err != nil {
		return err
	}
	// need to reset all relevant keys because of https://github.com/spf13/viper/issues/1106
	if err := c.SetContextKey("token", c.Token); err != nil {
		return err
	}
	if err := c.SetContextKey("refreshtoken", c.RefreshToken); err != nil {
		return err
	}
	if err := c.SetContextKey("user_email", c.UserEmail); err != nil {
		return err
	}
	c, _ = context.GetCurrentContext() //nolint:errcheck // falls back to the zero context in this shell code
	// call check user session which will trigger workspace switcher flow
	return CheckUserSession(&c, astroV1Client, out)
}

// NameOrIDAnswer is what answers the question a switch naming no
// Organization asks.
const NameOrIDAnswer = "the Organization name or ID as an argument"

// Switch makes the Organization named, by name or id, current, or, with no
// name, the one picked from a menu drawn on out. The login check that follows
// a switch picks the Organization's Workspace, and may ask for one on out too.
func Switch(ctx http_context.Context, orgNameOrID string, astroV1Client astrov1.APIClient, out io.Writer) (*Switched, error) {
	// get current context
	c, err := context.GetCurrentContext()
	if err != nil {
		return nil, err
	}

	// get target org
	var targetOrg *astrov1.Organization
	switch {
	case orgNameOrID == "":
		targetOrg, err = getOrganizationSelection(out, astroV1Client)
		if err != nil {
			return nil, err
		}
	case util.IsCUID(orgNameOrID):
		// Input looks like a CUID — fetch directly by ID
		targetOrg, err = GetOrganization(orgNameOrID, astroV1Client)
		if err != nil {
			return nil, err
		}
	default:
		// Input is a name — paginate through all orgs to find it
		targetOrg, err = findOrganizationByName(ctx, orgNameOrID, astroV1Client)
		if err != nil {
			return nil, err
		}
	}
	if targetOrg == nil {
		return nil, errInvalidOrganizationName
	}

	now := &Switched{Organization: OrganizationInfo{Name: targetOrg.Name, ID: targetOrg.Id, IsCurrent: true}}
	if targetOrg.Id == c.Organization {
		return now, nil
	}
	if err := SwitchWithContext(c.Domain, targetOrg, astroV1Client, out); err != nil {
		return nil, err
	}
	now.Changed = true
	return now, nil
}

// exportFileStem is the Organization's name as the default export file starts
// with: lowercased, without spaces, and with every character a path treats as
// a separator (a slash, a backslash, a Windows drive colon) turned into a dash,
// so the name, which another Organization Owner can set, names a file in the
// working directory and never a path out of it.
func exportFileStem(orgName string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case ' ':
			return -1
		case '/', '\\', ':':
			return '-'
		}
		return r
	}, strings.ToLower(orgName))
}

// ExportAuditLogs writes the audit logs of the Organization orgName names, or
// the current one, from earliest days back, gzipped, to filePath, or to a
// file named for the Organization and the date when it is empty. It returns
// what it wrote, and prints nothing.
func ExportAuditLogs(astroV1Client astrov1.APIClient, orgName, filePath string, earliest int) (*AuditLogExport, error) {
	var orgID string
	or, err := ListOrganizations(astroV1Client)
	if err != nil {
		return nil, err
	}
	if orgName == "" {
		// get current context
		c, err := context.GetCurrentContext()
		if err != nil {
			return nil, err
		}
		orgID = c.Organization
		for i := range or {
			if orgID == or[i].Id {
				orgName = or[i].Name
				break
			}
		}
	} else {
		for i := range or {
			if orgName == or[i].Name {
				orgID = or[i].Id
				break
			}
		}
		if orgID == "" {
			return nil, errInvalidOrganizationName
		}
	}
	// One reading of the clock, so the date in the file's name and the day
	// its logs start from cannot straddle a midnight.
	asOf := auditLogsClock()
	// A name the CLI made up is published through a temp file and a rename,
	// which replaces a symlink already sitting at it in the working directory
	// (a project's, say) rather than writing through it, and leaves an earlier
	// export in place if this one fails. --output-file is the user's to point
	// anywhere, and is written as given.
	defaultName := filePath == ""
	if defaultName {
		orgName = exportFileStem(orgName)

		date := "-" + asOf.Format("20060102")
		filePath = fmt.Sprintf("%s-logs-%d-day%s%s.ndjson.gz", orgName, earliest, pluralize(earliest), date)
	}

	startDate := asOf.AddDate(0, 0, -earliest)
	organizationAuditLogsParams := &astrov1.GetOrganizationAuditLogsParams{
		StartDate: &startDate,
	}
	resp, err := astroV1Client.GetOrganizationAuditLogsWithResponse(http_context.Background(), orgID, organizationAuditLogsParams)
	if err != nil {
		return nil, err
	}
	err = astrov1.NormalizeAPIError(resp.HTTPResponse, resp.Body)
	if err != nil {
		return nil, err
	}

	// The v1 audit-logs endpoint responds with Content-Encoding: gzip, so Go's
	// HTTP transport transparently decompresses the body and resp.Body is raw
	// NDJSON. Re-compress it here so the exported .gz file is a valid gzip, as
	// it was before the v1 migration. Guard against an already-gzipped body in
	// case the transport does not decompress it (e.g. a proxy strips the header).
	body, err := ensureGzip(resp.Body)
	if err != nil {
		return nil, err
	}

	// An export is the Organization's member activity: the exporter's alone
	// until they choose to share it. The mode is applied as given by the
	// default-name write (fsatomic sets it on the file, whatever the umask),
	// and by os.WriteFile to an --output-file it creates; one that already
	// exists keeps the mode its owner gave it.
	//
	// An --output-file that is a regular file, or not there yet, is published
	// atomically too, so a failed export leaves the earlier one intact. One
	// that is a symlink, a device or a pipe (/dev/stdout, say) is written
	// through as given, since a rename onto it would replace it.
	filePerms := os.FileMode(0o600) //nolint:mnd // owner-only, as the comment above says
	atomic := defaultName
	if !atomic {
		switch info, statErr := os.Lstat(filePath); {
		case errors.Is(statErr, os.ErrNotExist):
			atomic = true
		case statErr == nil && info.Mode().IsRegular():
			atomic = true
			filePerms = info.Mode().Perm()
		}
	}
	if atomic {
		err = fsatomic.WriteFile(filePath, body, filePerms)
	} else {
		err = os.WriteFile(filePath, body, filePerms)
	}
	if err != nil {
		return nil, err
	}
	return &AuditLogExport{OutputFile: filePath, OrganizationID: orgID, Days: earliest, Bytes: len(body)}, nil
}

// ensureGzip returns a gzip-compressed copy of body, unless body is already
// gzip-compressed (identified by the 0x1f 0x8b magic bytes), in which case it
// is returned unchanged.
func ensureGzip(body []byte) ([]byte, error) {
	if len(body) >= 2 && body[0] == 0x1f && body[1] == 0x8b {
		return body, nil
	}

	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(body); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func pluralize(count int) string {
	if count > 1 {
		return "s"
	}
	return ""
}

// IsOrgHosted reports whether the current context's organization is hosted.
// It reads the context without its login (config.CurrentContextWithoutLogin):
// building the Astro tree asks it, for the flags `deployment create` and
// `update` take, on every command, and resolving a login can read the keyring
// or the vault.
func IsOrgHosted() bool {
	c, _ := config.CurrentContextWithoutLogin() //nolint:errcheck // falls back to the zero context in this shell code
	return c.OrganizationProduct == "HOSTED"
}
