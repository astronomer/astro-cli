package cmd

import (
	"flag"
	"os"
	"testing"

	"github.com/astronomer/astro-cli/pkg/testing/testenv"
)

// TestMain pins os.Args to a single non-test argument for the whole package run.
// Several tests execute cobra commands, which fall back to os.Args when no args
// are set. Left as-is, the go-test flags (or a slice a prior test mangled to
// empty) leak between tests and make cobra execution order-dependent under
// -shuffle. Restoring afterward leaves the real args for anything that runs later.
//
// The test flags are parsed first, while os.Args still holds them: m.Run parses
// only if nobody has, and from os.Args, so pinning before parsing made it read
// none — every run of this package ignored -run and -v and ran everything.
//
// It also watches what the commands publish through cliout.Renderer.Emit, and
// fails a passing run that published a shape no golden pins (schema_test.go).
func TestMain(m *testing.M) {
	flag.Parse()
	origArgs := os.Args
	os.Args = []string{"astro"}
	// No run in this package looks up the latest release in the background:
	// that is a request to the network, and one still in flight when a test
	// ends reads state the next test replaces.
	os.Setenv("NO_UPDATE_NOTIFIER", "1")
	// Opening a browser is refused over SSH (input.CanOpenBrowser): a run
	// over the developer's own SSH session must not change what these tests see.
	os.Unsetenv("SSH_CONNECTION")
	os.Unsetenv("SSH_TTY")
	// No login here asks a domain's Houston or Astro API about it: those are
	// requests to the network. A test that wants an answer sets its own.
	detectAPIHost = func(string) (string, bool) { return "", false }
	houstonAnswers = func(string) bool { return false }
	finish := testenv.Isolate()
	watching := emitWatch().Arm()
	code := m.Run()
	os.Args = origArgs
	os.Exit(finish(watching.Finish(code)))
}
