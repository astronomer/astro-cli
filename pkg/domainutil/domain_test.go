package domainutil

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/suite"
)

var (
	listOfURLs = []string{
		"cloud.astronomer.io",
		"cloud.astronomer-foo.io",
		"cloud.astronomer-bar.io",
		"cloud.astronomer-baz.io",
		"pr1234.fail.astronomer-foo.io",
		"pr1234.astronomer-foo.fail.io",
		"pr1234.astronomer-foo1.io",
		"pr1234.astroprnomer-foo.io",
		"pr123.astroprnomer-foo.io",
		"pr1234.astronomer-foo.io.fail",
		"pr1234.cloud.astronomer-bar.io",
		"pr1234.cloud.astronomer-baz.io",
		"pr12345.cloud.astronomer-baz.io",
		"pr1234.cloud1.astronomer-baz.io",
		"pr1234.cloud.astronomer-bar.io",
		"foo.pr1234.cloud.astronomer-baz.io",
		"pr123.cloud.astronomer-bar.io",
		"pr123.cloud.astronomer-baz.io",
		"pr1234.cloud.astronomer.io",
		"drum.cloud.astronomer-foo.io",
		"drum.cloud.astronomer.io",
	}
	listOfPRURLs = []string{
		"pr1234.astronomer-foo.io",
		"pr12345.astronomer-foo.io",
		"pr12346.astronomer-foo.io",
	}
	listOfPRs = []string{
		"pr1234",
		"pr12345",
		"pr12346",
	}
)

type Suite struct {
	suite.Suite
}

func TestDomainUtil(t *testing.T) {
	suite.Run(t, new(Suite))
}

func (s *Suite) TestFormatDomain() {
	s.Run("removes cloud from cloud.astronomer.io", func() {
		actual := FormatDomain("cloud.astronomer.io")
		s.Equal("astronomer.io", actual)
	})
	s.Run("removes cloud from cloud.astronomer-foo.io", func() {
		actual := FormatDomain("cloud.astronomer-foo.io")
		s.Equal("astronomer-foo.io", actual)
	})
	s.Run("removes https://cloud from cloud.astronomer-foo.io", func() {
		actual := FormatDomain("https://cloud.astronomer-foo.io")
		s.Equal("astronomer-foo.io", actual)
	})
	s.Run("removes trailing / from cloud.astronomer-foo.io", func() {
		actual := FormatDomain("https://cloud.astronomer-foo.io/")
		s.Equal("astronomer-foo.io", actual)
	})
	s.Run("removes cloud from cloud.astronomer-bar.io", func() {
		actual := FormatDomain("cloud.astronomer-bar.io")
		s.Equal("astronomer-bar.io", actual)
	})
	s.Run("removes https://cloud from cloud.astronomer-bar.io", func() {
		actual := FormatDomain("https://cloud.astronomer-bar.io")
		s.Equal("astronomer-bar.io", actual)
	})
	s.Run("removes cloud from cloud.astronomer-baz.io", func() {
		actual := FormatDomain("cloud.astronomer-baz.io")
		s.Equal("astronomer-baz.io", actual)
	})
	s.Run("removes https://cloud from cloud.astronomer-baz.io", func() {
		actual := FormatDomain("https://cloud.astronomer-baz.io")
		s.Equal("astronomer-baz.io", actual)
	})
	s.Run("removes cloud from pr1234.cloud.astronomer-foo.io", func() {
		actual := FormatDomain("pr1234.cloud.astronomer-foo.io")
		s.Equal("pr1234.astronomer-foo.io", actual)
	})
	s.Run("removes https://cloud from pr1234.cloud.astronomer-foo.io", func() {
		actual := FormatDomain("https://pr1234.cloud.astronomer-foo.io")
		s.Equal("pr1234.astronomer-foo.io", actual)
	})
	s.Run("sets default domain if one was not provided", func() {
		actual := FormatDomain("")
		s.Equal("astronomer.io", actual)
	})
	s.Run("does not mutate domain if cloud is not found in input", func() {
		actual := FormatDomain("fail.astronomer-foo.io")
		s.Equal("fail.astronomer-foo.io", actual)
	})
}

func (s *Suite) TestIsPrPreviewDomain() {
	s.Run("returns true if its pr preview domain", func() {
		for _, urlToCheck := range listOfPRURLs {
			actual := isPrPreviewDomain(urlToCheck)
			s.True(actual, urlToCheck+" should be true")
		}
	})
	s.Run("returns false if its not pr preview domain", func() {
		for _, urlToCheck := range listOfURLs {
			actual := isPrPreviewDomain(urlToCheck)
			s.False(actual, urlToCheck+" should be false")
		}
	})
}

func (s *Suite) TestGetPRSubDomain() {
	s.Run("returns pr subdomain for a valid PR preview domain", func() {
		for i, domainToCheck := range listOfPRURLs {
			actualPR, actualDomain := GetPRSubDomain(domainToCheck)
			s.Equal("astronomer-foo.io", actualDomain)
			s.Equal(listOfPRs[i], actualPR)
		}
	})
	s.Run("returns empty pr subdomain for domains that are not a PR Preview domain", func() {
		for _, domainToCheck := range listOfURLs {
			actualPRDomain, actualDomain := GetPRSubDomain(domainToCheck)
			s.Equal(domainToCheck, actualDomain)
			s.Equal("", actualPRDomain)
		}
	})
}

func (s *Suite) TestGetURLToEndpoint() {
	var prSubDomain, domain, expectedURL, endpoint string
	endpoint = "myendpoint"
	s.Run("returns localhost endpoint", func() {
		domain = "localhost"
		expectedURL = fmt.Sprintf("http://%s:8888/%s", domain, endpoint)
		actualURL := GetURLToEndpoint("http", domain, endpoint)
		s.Equal(expectedURL, actualURL)
	})
	s.Run("returns pr preview endpoint", func() {
		prSubDomain = "pr1234"
		domain = "pr1234.astronomer-foo.io"
		expectedURL = fmt.Sprintf("https://%s.api.%s/%s", prSubDomain, "astronomer-foo.io", endpoint)
		actualURL := GetURLToEndpoint("https", domain, endpoint)
		s.Equal(expectedURL, actualURL)
	})
	s.Run("returns cloud endpoint for prod", func() {
		domain = "astronomer.io"
		expectedURL = fmt.Sprintf("https://api.%s/%s", domain, endpoint)
		actualURL := GetURLToEndpoint("https", domain, endpoint)
		s.Equal(expectedURL, actualURL)
	})
	s.Run("returns cloud endpoint for dev", func() {
		domain = "astronomer-foo.io"
		expectedURL = fmt.Sprintf("https://api.%s/%s", domain, endpoint)
		actualURL := GetURLToEndpoint("https", domain, endpoint)
		s.Equal(expectedURL, actualURL)
	})
	s.Run("returns cloud endpoint for stage", func() {
		domain = "astronomer-bar.io"
		expectedURL = fmt.Sprintf("https://api.%s/%s", domain, endpoint)
		actualURL := GetURLToEndpoint("https", domain, endpoint)
		s.Equal(expectedURL, actualURL)
	})
	s.Run("returns cloud endpoint for perf", func() {
		domain = "astronomer-baz.io"
		expectedURL = fmt.Sprintf("https://api.%s/%s", domain, endpoint)
		actualURL := GetURLToEndpoint("https", domain, endpoint)
		s.Equal(expectedURL, actualURL)
	})
	s.Run("returns cloud endpoint for everything else", func() {
		domain = "someotherdomain.io"
		expectedURL = fmt.Sprintf("https://api.%s/%s", domain, endpoint)
		actualURL := GetURLToEndpoint("https", domain, endpoint)
		s.Equal(expectedURL, actualURL)
	})
}

func (s *Suite) TestPRPreviewOfAPIHost() {
	domain, ok := PRPreviewOfAPIHost("pr41517.api.astronomer-foo.io")
	s.True(ok)
	s.Equal("pr41517.astronomer-foo.io", domain)

	for _, host := range []string{"api.astronomer-foo.io", "pr41517.astronomer-foo.io", "pr41517.api.astronomer.io", "pr123.api.astronomer-foo.io"} {
		_, ok := PRPreviewOfAPIHost(host)
		s.False(ok, host)
	}
}

func (s *Suite) TestExpandShortName() {
	tests := map[string]string{
		"prod":                     "astronomer.io",
		"PROD":                     "astronomer.io",
		"pr1234":                   "pr1234",
		"astronomer.io":            "astronomer.io",
		"pr1234.astronomer-foo.io": "pr1234.astronomer-foo.io",
		"software.example.com":     "software.example.com",
		"Software.Example.com":     "Software.Example.com",
	}
	for name, want := range tests {
		s.Equal(want, ExpandShortName(name), name)
	}
}
