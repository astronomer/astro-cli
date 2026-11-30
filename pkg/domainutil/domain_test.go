package domainutil

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// listed sets CloudDomainsEnv for one test: foo.example.com and its
// subdomains, and bar.example.com alone.
func listed(t *testing.T) {
	t.Helper()
	t.Setenv(CloudDomainsEnv, " foo.example.com , *.foo.example.com,bar.example.com,,")
}

func TestFormatDomain(t *testing.T) {
	for in, want := range map[string]string{
		"cloud.astronomer.io":               "astronomer.io",
		"https://cloud.astronomer.io/":      "astronomer.io",
		"cloud.foo.example.com":             "foo.example.com",
		"https://cloud.foo.example.com":     "foo.example.com",
		"https://cloud.foo.example.com/":    "foo.example.com",
		"env1234.cloud.foo.example.com":     "env1234.foo.example.com",
		"https://env1234.cloud.foo.example": "env1234.foo.example",
		"":                                  "astronomer.io",
		"fail.foo.example.com":              "fail.foo.example.com",
	} {
		assert.Equal(t, want, FormatDomain(in), in)
	}
}

func TestParseCloudDomains(t *testing.T) {
	domains, parents := ParseCloudDomains(" Foo.Example.com , *.foo.example.com,bar.example.com,,*.")
	assert.Equal(t, []string{"foo.example.com", "bar.example.com"}, domains)
	assert.Equal(t, []string{"foo.example.com"}, parents)

	domains, parents = ParseCloudDomains("")
	assert.Empty(t, domains)
	assert.Empty(t, parents)
}

func TestIsAstroDomain(t *testing.T) {
	t.Run("only astronomer.io with nothing listed", func(t *testing.T) {
		t.Setenv(CloudDomainsEnv, "")
		assert.True(t, IsAstroDomain("astronomer.io"))
		assert.True(t, IsAstroDomain("Astronomer.io"))
		for _, d := range []string{"foo.example.com", "env1234.foo.example.com", "astronomer.io.example.com", ""} {
			assert.False(t, IsAstroDomain(d), d)
		}
	})

	t.Run("listed domains and their subdomains", func(t *testing.T) {
		listed(t)
		for _, d := range []string{"astronomer.io", "foo.example.com", "bar.example.com", "env1234.foo.example.com", "ENV1.Foo.Example.com"} {
			assert.True(t, IsAstroDomain(d), d)
		}
		for _, d := range []string{
			"env1234.bar.example.com",     // bar is listed alone, not as *.bar
			"a.env1234.foo.example.com",   // one label only
			"api.foo.example.com",         // the CLI's own API host
			"cloud.foo.example.com",       // and UI host
			"-bad.foo.example.com",        // not a DNS label
			"foo.example.com.example.org", // a suffix is not the domain
			"example.com",
		} {
			assert.False(t, IsAstroDomain(d), d)
		}
	})
}

func TestSplitSubdomain(t *testing.T) {
	listed(t)
	sub, parent := SplitSubdomain("env1234.foo.example.com")
	assert.Equal(t, "env1234", sub)
	assert.Equal(t, "foo.example.com", parent)

	for _, d := range []string{"foo.example.com", "env1234.bar.example.com", "astronomer.io", "env1234.cloud.foo.example.com"} {
		sub, parent := SplitSubdomain(d)
		assert.Empty(t, sub, d)
		assert.Equal(t, d, parent, d)
	}
}

func TestGetURLToEndpoint(t *testing.T) {
	listed(t)
	for domain, want := range map[string]string{
		"localhost":               "http://localhost:8888/myendpoint",
		"astronomer.io":           "https://api.astronomer.io/myendpoint",
		"foo.example.com":         "https://api.foo.example.com/myendpoint",
		"env1234.foo.example.com": "https://env1234.api.foo.example.com/myendpoint",
		"env1234.bar.example.com": "https://api.env1234.bar.example.com/myendpoint",
		"someotherdomain.io":      "https://api.someotherdomain.io/myendpoint",
	} {
		assert.Equal(t, want, GetURLToEndpoint("https", domain, "myendpoint"), domain)
	}
}

func TestSubdomainOfAPIHost(t *testing.T) {
	listed(t)
	domain, ok := SubdomainOfAPIHost("env41517.api.foo.example.com")
	assert.True(t, ok)
	assert.Equal(t, "env41517.foo.example.com", domain)

	for _, host := range []string{"api.foo.example.com", "env41517.foo.example.com", "env41517.api.astronomer.io", "env41517.api.bar.example.com"} {
		_, ok := SubdomainOfAPIHost(host)
		assert.False(t, ok, host)
	}
}

func TestExpandShortName(t *testing.T) {
	for name, want := range map[string]string{
		"prod":                    "astronomer.io",
		"PROD":                    "astronomer.io",
		"foo":                     "foo",
		"env1234":                 "env1234",
		"astronomer.io":           "astronomer.io",
		"env1234.foo.example.com": "env1234.foo.example.com",
		"Software.Example.com":    "Software.Example.com",
	} {
		assert.Equal(t, want, ExpandShortName(name), name)
	}
}
