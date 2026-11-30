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

// label is one DNS label.
var label = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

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
