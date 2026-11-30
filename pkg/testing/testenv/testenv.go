// Package testenv is the root module's front for pkg/testenv, the shared module
// that isolates a test binary from the machine (see its documentation and
// docs/architecture.md, "Tests never touch the machine"). It adds the one thing
// the shared module cannot know: the root's test binaries link pkg/secrets, so
// they get its in-memory keyring and its count of refused OS keychain requests.
// Every root test package's TestMain is testenv.Main(m).
package testenv

import (
	"os"
	"testing"

	"github.com/astronomer/astro-cli/pkg/secrets"
	shared "github.com/astronomer/astro-cli/pkg/testenv"
)

// options are the keyring hooks every root test binary passes.
func options() shared.Options {
	return shared.Options{MockKeyring: secrets.MockKeyringForTests, KeyringRefusals: secrets.OSKeyringRefusals}
}

// CloudDomains is the ASTRO_CLOUD_DOMAINS (domainutil.CloudDomainsEnv, which
// this package cannot import) every root test binary runs with: the test domains that count as Astro domains beside astronomer.io.
const CloudDomains = "foo.example.com,bar.example.com,baz.example.com,*.foo.example.com"

// Isolate makes the test binary hermetic and returns the function that ends the
// run: finish := Isolate(); os.Exit(finish(m.Run())). See pkg/testenv.
func Isolate() (finish func(code int) int) {
	finish = shared.Isolate(options())
	if err := os.Setenv("ASTRO_CLOUD_DOMAINS", CloudDomains); err != nil {
		panic(err)
	}
	return finish
}

// Main is the whole TestMain of a package with nothing to add to it.
func Main(m *testing.M) {
	finish := Isolate()
	os.Exit(finish(m.Run()))
}

// RequireTemp exits unless every path is in the test home or the temporary
// directory, as a helper process that writes the config checks first.
func RequireTemp(paths ...string) { shared.RequireTemp(paths...) }
