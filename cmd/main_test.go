package cmd

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	// No login here asks a domain whether it serves the Astro API: that is a
	// request to the network. A test that wants an answer sets its own.
	detectAPIHost = func(string) (string, bool) { return "", false }
	os.Exit(m.Run())
}
