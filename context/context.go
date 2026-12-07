package context

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/astronomer/astro-cli/config"
	"github.com/astronomer/astro-cli/pkg/domainutil"
	"github.com/astronomer/astro-cli/pkg/input"
)

var contextDeleteWarnMsg = "Delete the current context %s?"

// ContextExists checks to see if context exist in config
func Exists(domain string) bool {
	c := config.Context{Domain: domain}

	return c.ContextExists()
}

// GetCurrentContext gets the current contxt set in the config
// Is a convenience wrapp around config.GetCurrentContext()
// Returns full Context struct
func GetCurrentContext() (config.Context, error) {
	return config.GetCurrentContext()
}

// GetContext gets the specified context by domain name
// Returns the matching Context struct
func GetContext(domain string) (config.Context, error) {
	c := config.Context{Domain: domain}
	return c.GetContext()
}

// SetContext creates or updates a contexts domain name
// Returns an error
func SetContext(domain string) error {
	c := config.Context{Domain: domain}
	return c.SetContext()
}

// Switch switches to context of domain
func Switch(domain string) error {
	// Create context if it does not exist
	if !Exists(domain) {
		// Save new context since it did not exists
		err := SetContext(domain)
		if err != nil {
			return err
		}
	}
	c := config.Context{Domain: domain}
	return c.SwitchContext()
}

// Info is one saved context, as `astro context list` and `astro context
// switch` publish it. The login itself is never part of it.
type Info struct {
	Domain         string `json:"domain"`
	UserEmail      string `json:"user_email"`
	OrganizationID string `json:"organization_id"`
	WorkspaceID    string `json:"workspace_id"`
	// IsCurrent is whether commands run here use this context now, which
	// ASTRO_DOMAIN decides when it is set.
	IsCurrent bool `json:"is_current"`
}

// InfoList is `astro context list`: every saved context, sorted by domain.
type InfoList struct {
	Contexts []Info `json:"contexts"`
}

// Removal is what `astro context delete` did.
type Removal struct {
	Domain string `json:"domain"`
	Action string `json:"action"`
}

// List returns the contexts saved on this machine, in order. Like the
// table it always printed, it fails when no context is current.
func List() (InfoList, error) {
	// No current context is read: reading one reads its login, which can
	// mean waiting on the keyring. saved marks the current domain's.
	list, _, err := saved()
	if err != nil {
		return InfoList{}, err
	}
	if !slices.ContainsFunc(list.Contexts, func(i Info) bool { return i.IsCurrent }) {
		// None is current: no current domain at all, or one with no saved
		// context.
		if _, err := config.GetCurrentDomain(); err != nil {
			return InfoList{}, err
		}
		return InfoList{}, config.ErrNotConnected
	}
	return list, nil
}

// saved reads the contexts without their logins: nothing here needs one, and
// reading one can mean waiting on the keyring. Alongside them, the key the
// config files each under, which is how a domain finds its own.
func saved() (InfoList, []string, error) {
	contexts, err := config.ListContexts()
	if err != nil {
		return InfoList{}, nil, err
	}
	current, _ := config.GetCurrentDomain() //nolint:errcheck // with no current context none is marked
	keys := slices.Sorted(maps.Keys(contexts.Contexts))
	list := InfoList{Contexts: make([]Info, 0, len(keys))}
	for _, key := range keys {
		ctx := contexts.Contexts[key]
		domain := ctx.Domain
		if domain == "" {
			domain = strings.ReplaceAll(key, "_", ".")
		}
		list.Contexts = append(list.Contexts, Info{
			Domain:         domain,
			UserEmail:      ctx.UserEmail,
			OrganizationID: ctx.Organization,
			WorkspaceID:    ctx.Workspace,
			IsCurrent:      current != "" && key == contextKey(current),
		})
	}
	return list, keys, nil
}

// contextKey is the key the config files domain's context under. Viper
// lowercases every key it reads.
func contextKey(domain string) string {
	return strings.ToLower(strings.ReplaceAll(domain, ".", "_"))
}

// Saved returns the context saved as current, the one a switch just wrote,
// whether or not ASTRO_DOMAIN outranks it in this shell.
func Saved() (Info, error) {
	domain := config.CFG.Context.GetHomeString()
	list, keys, err := saved()
	if err != nil {
		return Info{}, err
	}
	if i := slices.Index(keys, contextKey(domain)); domain != "" && i >= 0 {
		return list.Contexts[i], nil
	}
	return Info{}, fmt.Errorf("%w: %s", config.ErrContextNotExist, domain)
}

// SwitchTo makes the APC context for domain current, creating it if needed,
// and returns it as it now is.
func SwitchTo(domain string) (Info, error) {
	if err := Switch(domain); err != nil {
		return Info{}, err
	}
	return Saved()
}

// Delete removes the saved context for domain. Deleting the current one asks
// first, unless noPrompt; a declined delete is input.ErrAborted. It prints
// nothing: what it did is the command's to render.
func Delete(domain string, noPrompt bool) (*Removal, error) {
	currentCtx, _ := GetCurrentContext() //nolint:errcheck // error deliberately ignored in this shell code
	if currentCtx.Domain != "" && currentCtx.Domain == domain && !noPrompt {
		if err := input.ConfirmOrAbort(fmt.Sprintf(contextDeleteWarnMsg, domain), input.AnsweredBy("--yes")); err != nil {
			return nil, err
		}
	}

	c := config.Context{Domain: domain}
	err := c.DeleteContext()
	if errors.Is(err, config.ErrContextNotExist) {
		// The error names the context already; the prefix below would print
		// it twice.
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("deleting context %s: %w", domain, err)
	}

	if currentCtx.Domain == domain {
		if err := config.ResetCurrentContext(); err != nil {
			return nil, err
		}
	}
	return &Removal{Domain: domain, Action: "deleted"}, nil
}

// IsCloudContext reports whether the current context is on Astro rather than
// Astro Private Cloud: whether its domain is Astro's (IsCloudDomain). With no
// current context, or one the config does not hold or cannot read, it is
// Astro, as on a fresh machine.
//
// It never reads the login (config.CurrentContextWithoutLogin). The root asks
// it on every command, to choose which tree to build, and resolving a login
// can read the keyring or the vault, rewrite the config and warn on stderr. A
// command that needs the login reads it itself.
func IsCloudContext() bool {
	c, err := config.CurrentContextWithoutLogin()
	if err != nil {
		return true
	}
	return IsCloudDomain(c.Domain)
}

// IsCloudDomain returns whether the given domain is related to cloud platform or not
func IsCloudDomain(domain string) bool {
	// Case when user is connected to localhost && internal.localhost.platform (1.x: local.platform) is set to cloud in astro config.
	// Only localhost itself: a domain that merely contains the word (localhost.example.com) is
	// someone else's host, and a cloud login there would hand it an Astro token.
	// The setting alone decides localhost, whatever its saved context holds.
	if domain == domainutil.LocalDomain {
		return config.CFG.LocalPlatform.GetString() == config.CloudPlatform
	}
	return isAstroHost(domain)
}

// isAstroHost reports whether domain is astronomer.io, or a domain an Astro
// login saved a context for, as someone might write it: with https:// in
// front, a trailing slash, or the cloud UI's host (cloud.<domain>, or
// <label>.cloud.<rest> for <label>.<rest>).
func isAstroHost(domain string) bool {
	d := strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(domain, "https://"), "/"))
	candidates := []string{d}
	if rest, ok := strings.CutPrefix(d, "cloud."); ok {
		candidates = append(candidates, rest)
	}
	if label, rest, ok := strings.Cut(d, ".cloud."); ok && !strings.Contains(label, ".") {
		candidates = append(candidates, label+"."+rest)
	}
	for _, c := range candidates {
		if c == domainutil.DefaultDomain || config.IsSavedAstroContext(c) {
			return true
		}
	}
	return false
}
