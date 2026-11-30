package domainutil

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
)

const (
	DefaultDomain = "astronomer.io"
	LocalDomain   = "localhost"
)

// CloudDomainsEnv lists Astro domains beyond astronomer.io, comma-separated.
// An entry is a domain, whose API is api.<domain>, or *.<domain>, which makes
// each one-label subdomain <label>.<domain> a domain of its own, whose API is
// <label>.api.<domain>.
const CloudDomainsEnv = "ASTRO_CLOUD_DOMAINS"

var (
	environmentShortNames = map[string]string{
		"prod": DefaultDomain,
	}

	// label is one DNS label.
	label = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
)

// ExpandShortName turns the short name of an Astronomer environment into its
// host. Any other name comes back unchanged.
func ExpandShortName(name string) string {
	if host, ok := environmentShortNames[strings.ToLower(name)]; ok {
		return host
	}
	return name
}

// CloudDomains reads CloudDomainsEnv: the domains it lists, and the parents
// it lists as *.<parent>.
func CloudDomains() (domains, parents []string) {
	return ParseCloudDomains(os.Getenv(CloudDomainsEnv))
}

// ParseCloudDomains splits a CloudDomainsEnv value into domains and parents.
func ParseCloudDomains(raw string) (domains, parents []string) {
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.ToLower(strings.TrimSpace(entry))
		if parent, ok := strings.CutPrefix(entry, "*."); ok {
			if parent != "" {
				parents = append(parents, parent)
			}
			continue
		}
		if entry != "" {
			domains = append(domains, entry)
		}
	}
	return domains, parents
}

// IsAstroDomain reports whether domain is astronomer.io or one that
// CloudDomainsEnv lists.
func IsAstroDomain(domain string) bool {
	domain = strings.ToLower(domain)
	if domain == DefaultDomain {
		return true
	}
	domains, _ := CloudDomains()
	if slices.Contains(domains, domain) {
		return true
	}
	sub, _ := SplitSubdomain(domain)
	return sub != ""
}

// SplitSubdomain splits a domain that is a one-label subdomain of a parent
// CloudDomainsEnv lists into that label and the parent. Any other domain
// comes back whole, with an empty label.
func SplitSubdomain(domain string) (sub, parent string) {
	_, parents := CloudDomains()
	first, rest, ok := strings.Cut(strings.ToLower(domain), ".")
	if !ok || first == "api" || first == "cloud" || !label.MatchString(first) || !slices.Contains(parents, rest) {
		return "", domain
	}
	return first, rest
}

// SubdomainOfAPIHost returns the domain whose API an API host serves, when
// that domain is a subdomain SplitSubdomain splits: <label>.api.<parent>
// serves <label>.<parent>.
func SubdomainOfAPIHost(host string) (string, bool) {
	_, parents := CloudDomains()
	first, rest, ok := strings.Cut(strings.ToLower(host), ".")
	if !ok || !label.MatchString(first) {
		return "", false
	}
	parent, ok := strings.CutPrefix(rest, "api.")
	if !ok || !slices.Contains(parents, parent) {
		return "", false
	}
	return first + "." + parent, true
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
	if sub, parent := SplitSubdomain(domain); sub != "" {
		return fmt.Sprintf("%s://%s.api.%s/%s", protocol, sub, parent, endpoint)
	}
	return fmt.Sprintf("%s://api.%s/%s", protocol, domain, endpoint)
}
