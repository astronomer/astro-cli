package domainutil

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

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

func TestAPIHostCandidates(t *testing.T) {
	assert.Equal(t, []string{"api.foo.example.com", "foo.api.example.com"}, APIHostCandidates("foo.example.com"))
	assert.Equal(t, []string{"api.env1234.foo.example.com", "env1234.api.foo.example.com"}, APIHostCandidates("Env1234.Foo.example.com"))
	assert.Equal(t, []string{"api.example.com"}, APIHostCandidates("example.com"), "a two-label domain has one place for its API")
}

func TestAPIHostBase(t *testing.T) {
	for host, want := range map[string]string{
		"api.astronomer.io":           "astronomer.io",
		"api.foo.example.com":         "foo.example.com",
		"env1234.api.foo.example.com": "foo.example.com",
		"other.example.com":           "other.example.com",
	} {
		assert.Equal(t, want, APIHostBase(host), host)
	}
}

func TestDomainOfAPIHost(t *testing.T) {
	domain, ok := DomainOfAPIHost("env41517.api.foo.example.com")
	assert.True(t, ok)
	assert.Equal(t, "env41517.foo.example.com", domain)

	for _, host := range []string{"api.foo.example.com", "env41517.foo.example.com", "a.b.api.foo.example.com", "env41517.api."} {
		_, ok := DomainOfAPIHost(host)
		assert.False(t, ok, host)
	}
}

func TestGetURLToEndpoint(t *testing.T) {
	for domain, want := range map[string]string{
		"localhost":       "http://localhost:8888/myendpoint",
		"astronomer.io":   "https://api.astronomer.io/myendpoint",
		"foo.example.com": "https://api.foo.example.com/myendpoint",
	} {
		assert.Equal(t, want, GetURLToEndpoint("https", domain, "myendpoint"), domain)
	}
	assert.Equal(t, "https://env1.api.foo.example.com/v1", URLOnHost("https", "env1.api.foo.example.com", "v1"))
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
