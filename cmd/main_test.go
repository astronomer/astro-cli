package cmd

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	// No login here asks a domain's Houston or Astro API about it: those are
	// requests to the network. A test that wants an answer sets its own.
	detectAPIHost = func(string) (string, bool) { return "", false }
	houstonAnswers = func(string) bool { return false }
	os.Exit(m.Run())
}
