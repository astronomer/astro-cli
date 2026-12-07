package testing

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/spf13/afero"
	"github.com/stretchr/testify/require"

	"github.com/astronomer/astro-cli/config"
	"github.com/astronomer/astro-cli/pkg/httputil"
)

const (
	LocalPlatform         = "local"
	CloudPlatform         = "cloud"
	CloudFooPlatform      = "foo"
	CloudBazPlatform      = "baz"
	CloudBarPlatform      = "bar"
	CloudSubdomain        = "subdomain"
	SoftwarePlatform      = "software"
	Initial               = "initial"
	ErrorReturningContext = "error"
)

// testAPIHosts are the saved Astro API hosts of the test platforms whose
// domain is not astronomer.io.
var testAPIHosts = map[string]string{
	CloudFooPlatform: "api.foo.example.com",
	CloudBarPlatform: "api.bar.example.com",
	CloudBazPlatform: "api.baz.example.com",
	CloudSubdomain:   "env1234.api.foo.example.com",
}

var perm os.FileMode = 0o600

// RoundTripFunc
type RoundTripFunc func(req *http.Request) *http.Response

// RoundTrip
func (f RoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req), nil
}

// NewTestClient returns *httputil.HTTPClient with Transport replaced to avoid making real calls
func NewTestClient(fn RoundTripFunc) *httputil.HTTPClient {
	testClient := httputil.NewHTTPClient()
	testClient.HTTPClient.Transport = fn
	return testClient
}

func GetEnv(key, fallback string) string {
	if value, ok := os.LookupEnv(key); ok {
		return value
	}
	return fallback
}

func NewTestConfig(platform string) []byte {
	testConfig := `cloud:
  api:
    port: "443"
    protocol: https
    ws_protocol: wss
local:
  enabled: true
  host: http://localhost:8871/v1
duplicate_volumes: true
context: %s
contexts:
  %s:
    domain: %s
    token: token
    last_used_workspace: ck05r3bor07h40d02y2hw4n4v
    workspace: ck05r3bor07h40d02y2hw4n4v
    organization: test-org-id
    organization_short_name: test-org-short-name
disable_env_objects: false
`
	switch platform {
	case CloudPlatform:
		testConfig = fmt.Sprintf(testConfig, "astronomer.io", strings.Replace("astronomer.io", ".", "_", -1), "astronomer.io")
	case CloudFooPlatform:
		testConfig = fmt.Sprintf(testConfig, "foo.example.com", strings.Replace("foo.example.com", ".", "_", -1), "foo.example.com")
	case CloudBarPlatform:
		testConfig = fmt.Sprintf(testConfig, "bar.example.com", strings.Replace("bar.example.com", ".", "_", -1), "bar.example.com")
	case CloudBazPlatform:
		testConfig = fmt.Sprintf(testConfig, "baz.example.com", strings.Replace("baz.example.com", ".", "_", -1), "baz.example.com")
	case SoftwarePlatform:
		testConfig = fmt.Sprintf(testConfig, "apc.example.net", strings.Replace("apc.example.net", ".", "_", -1), "apc.example.net")
		// An APC login saves no organization.
		testConfig = strings.Replace(testConfig, "    organization: test-org-id\n    organization_short_name: test-org-short-name\n", "", 1)
	case LocalPlatform:
		testConfig = fmt.Sprintf(testConfig, "localhost", "localhost", "localhost")
	case Initial:
		testConfig = ""

	case CloudSubdomain:
		testConfig = fmt.Sprintf(testConfig, "env1234.foo.example.com", strings.Replace("env1234.foo.example.com", ".", "_", -1), "env1234.foo.example.com")
	case ErrorReturningContext:
		// this is an error returning case
		testConfig = fmt.Sprintf(testConfig, "error", "error", "error")
		testConfig = strings.Replace(testConfig, "context: error", "context: ", 1)
	default:
		testConfig = fmt.Sprintf(testConfig, "localhost", "localhost", "localhost")
	}
	// The test domains other than astronomer.io are Astro ones the way a real
	// login to one makes them: with the API host it found saved.
	if host, ok := testAPIHosts[platform]; ok {
		testConfig = strings.Replace(testConfig, "    token: token\n", "    token: token\n    api_host: "+host+"\n", 1)
	}
	cfg := []byte(testConfig)
	return cfg
}

func InitTestConfig(platform string) {
	// fake filesystem
	fs := afero.NewMemMapFs()
	configYaml := NewTestConfig(platform)
	// Where InitConfig will look, which HomeConfigFile is not for a test that
	// runs before any other reached InitConfig.
	err := afero.WriteFile(fs, config.HomeConfigFileForTesting(), configYaml, perm)
	config.InitConfig(fs)
	if err != nil {
		panic(err)
	}
}

// StringContains Verify if the string t contains all the substring part of tt
func StringContains(tt []string, t string) bool {
	for _, tUnit := range tt {
		if !strings.Contains(t, tUnit) {
			return false
		}
	}
	return true
}

func MockUserInput(t *testing.T, i string) func() {
	input := []byte(i)
	r, w, err := os.Pipe()
	require.NoError(t, err)
	_, err = w.Write(input)
	if err != nil {
		t.Error(err)
	}
	w.Close()

	// set os.Stdin = new stdin, and return function to defer in the test
	realStdin := os.Stdin
	os.Stdin = r
	return func() { os.Stdin = realStdin }
}

// This handles a bug in ginkgo when testing cobra commands. Essentially when no arguments are supplied
// Cobra uses os.Args[1:] as the arguments to the command. This causes a panic when os.Args is empty or
// if it contains a ginkgo argument.
func SetupOSArgsForGinkgo() func() {
	origArgs := os.Args
	newArgs := []string{}
	for i := range origArgs {
		if !(strings.Contains(origArgs[i], "ginkgo") || strings.Contains(origArgs[i], "test")) {
			newArgs = append(newArgs, origArgs[i])
		}
	}
	// The filter can leave nothing: a test binary's own path contains "test"
	// (cloud.test), as does every -test.* flag. Cobra reads os.Args[0], so
	// it must never be empty.
	if len(newArgs) > 0 {
		os.Args = newArgs
	} else {
		os.Args = []string{"single-arg-for-cobra"}
	}
	return func() {
		os.Args = origArgs
	}
}
