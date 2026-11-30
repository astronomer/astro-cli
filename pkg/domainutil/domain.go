package domainutil

import (
	"fmt"
	"strings"
)

const (
	DefaultDomain = "astronomer.io"
	LocalDomain   = "localhost"
)

var environmentShortNames = map[string]string{
	"prod": DefaultDomain,
}

// ExpandShortName turns the short name of an Astronomer environment into its
// host. Any other name comes back unchanged.
func ExpandShortName(name string) string {
	if host, ok := environmentShortNames[strings.ToLower(name)]; ok {
		return host
	}
	return name
}

// APIHostCandidates are the hosts the Astro API of domain may be served on:
// api.<domain>, and for a domain of more than two labels, <label>.api.<rest>,
// the API of a domain that is one label below another.
func APIHostCandidates(domain string) []string {
	domain = strings.ToLower(domain)
	hosts := []string{"api." + domain}
	if first, rest, ok := strings.Cut(domain, "."); ok && strings.Contains(rest, ".") {
		hosts = append(hosts, first+".api."+rest)
	}
	return hosts
}

// APIHostBase is the domain an API host sits under: what follows "api." in
// it. api.<d> and <label>.api.<d> are both under <d>.
func APIHostBase(host string) string {
	if rest, ok := strings.CutPrefix(host, "api."); ok {
		return rest
	}
	if _, rest, ok := strings.Cut(host, ".api."); ok {
		return rest
	}
	return host
}

// DomainOfAPIHost is the domain an API host of the form <label>.api.<d>
// serves: <label>.<d>. An api.<d> host is not of that form.
func DomainOfAPIHost(host string) (string, bool) {
	label, rest, ok := strings.Cut(strings.ToLower(host), ".api.")
	if !ok || label == "" || strings.Contains(label, ".") || rest == "" {
		return "", false
	}
	return label + "." + rest, true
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

func GetURLToEndpoint(protocol, domain, endpoint string) string {
	if domain == LocalDomain {
		return fmt.Sprintf("%s://%s:8888/%s", "http", domain, endpoint)
	}
	return fmt.Sprintf("%s://api.%s/%s", protocol, domain, endpoint)
}

// URLOnHost is the URL of endpoint on an API host.
func URLOnHost(protocol, host, endpoint string) string {
	return fmt.Sprintf("%s://%s/%s", protocol, host, endpoint)
}
