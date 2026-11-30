package domainutil

import (
	"fmt"
	"regexp"
	"strings"
)

const (
	DefaultDomain = "astronomer.io"
	LocalDomain   = "localhost"
)

var (
	// PRPreviewDomainRegex matches the domain of a PR preview: prNNNN below a
	// non-production Astronomer domain.
	PRPreviewDomainRegex = regexp.MustCompile(`^(pr\d{4,6})\.astronomer-[a-z]+\.io$`)
	prPreviewAPIHost     = regexp.MustCompile(`^(pr\d{4,6})\.api\.(astronomer-[a-z]+\.io)$`)

	environmentShortNames = map[string]string{
		"prod": DefaultDomain,
	}
)

// ExpandShortName turns the short name of an Astronomer environment into its
// host. Any other name comes back unchanged.
func ExpandShortName(name string) string {
	if host, ok := environmentShortNames[strings.ToLower(name)]; ok {
		return host
	}
	return name
}

func FormatDomain(domain string) string {
	if strings.Contains(domain, "cloud") {
		domain = strings.Replace(domain, "cloud.", "", 1)
		domain = strings.Replace(domain, "https://", "", 1)
		domain = strings.TrimRight(domain, "/") // removes trailing / if present
	} else if domain == "" {
		domain = DefaultDomain
	}

	return domain
}

// PRPreviewOfAPIHost returns the domain of the PR preview that an API host
// belongs to: prNNNN.api.<domain> belongs to prNNNN.<domain>.
func PRPreviewOfAPIHost(host string) (string, bool) {
	m := prPreviewAPIHost.FindStringSubmatch(host)
	if m == nil {
		return "", false
	}
	return m[1] + "." + m[2], true
}

func isPrPreviewDomain(domain string) bool {
	return PRPreviewDomainRegex.MatchString(domain)
}

func GetPRSubDomain(domain string) (prSubDomain, restOfDomain string) {
	if isPrPreviewDomain(domain) {
		prSubDomain, domain, _ = strings.Cut(domain, ".")
	}
	return prSubDomain, domain
}

func GetURLToEndpoint(protocol, domain, endpoint string) string {
	var addr, prSubDomain string

	switch domain {
	case LocalDomain:
		addr = fmt.Sprintf("%s://%s:8888/%s", "http", domain, endpoint)
		return addr
	default:
		if isPrPreviewDomain(domain) {
			prSubDomain, domain = GetPRSubDomain(domain)
			addr = fmt.Sprintf("%s://%s.api.%s/%s", protocol, prSubDomain, domain, endpoint)
			return addr
		}
		addr = fmt.Sprintf("%s://api.%s/%s", protocol, domain, endpoint)
	}
	return addr
}
