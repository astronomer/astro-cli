package httputil

import (
	"bytes"
	httpContext "context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/pkg/errors"
	"golang.org/x/net/context/ctxhttp"
)

var ErrorBaseURL = errors.New("invalid baseurl")

// HTTPClient returns an HTTP Client struct that can execute HTTP requests
type HTTPClient struct {
	HTTPClient *http.Client
}

// HTTPResponse houses respnse object
type HTTPResponse struct {
	Raw  *http.Response
	Body string
}

// DoOptions are options passed to the HTTPClient.Do function
type DoOptions struct {
	Data    []byte
	Context httpContext.Context
	Headers map[string]string
	Method  string
	Path    string
}

// NewHTTPClient returns a new HTTP Client. It follows redirects as
// http.DefaultClient does, except from https to plain http
// (RefuseDowngradeRedirect): the requests it makes carry the context's token.
func NewHTTPClient() *HTTPClient {
	return &HTTPClient{
		HTTPClient: &http.Client{CheckRedirect: RefuseDowngradeRedirect},
	}
}

// maxRedirects is net/http's own limit, which a CheckRedirect of our own
// replaces and so has to keep.
const maxRedirects = 10

// schemeHTTPS is the scheme a followed redirect may not leave.
const schemeHTTPS = "https"

// ErrDowngradeRedirect is a redirect from https to plain http, which
// RefuseDowngradeRedirect will not follow.
var ErrDowngradeRedirect = errors.New("redirected from https to http; not following it")

// RefuseDowngradeRedirect is an http.Client CheckRedirect that follows
// redirects as the default policy does, up to the same ten, except from https
// to plain http. Go keeps a request's Authorization header on a redirect to
// the same host whatever the scheme, so following one would send the token
// unencrypted.
func RefuseDowngradeRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	if via[0].URL.Scheme == schemeHTTPS && req.URL.Scheme != schemeHTTPS {
		return ErrDowngradeRedirect
	}
	return nil
}

// ErrCrossHostRedirect is a redirect to another host, which
// RefuseCrossHostRedirect does not follow.
var ErrCrossHostRedirect = errors.New("redirected to another host; not following it")

// RefuseCrossHostRedirect is RefuseDowngradeRedirect for a client whose
// requests carry a credential in their body, which net/http resends on a 307
// or a 308 to wherever it points: Go drops Authorization on a redirect to
// another host, but not a body. It refuses a 307 or a 308 to another host;
// any other redirect, which net/http follows as a GET with no body, and one
// to the same host (an upgrade from http to https on it included), it
// follows as RefuseDowngradeRedirect does.
func RefuseCrossHostRedirect(req *http.Request, via []*http.Request) error {
	if err := RefuseDowngradeRedirect(req, via); err != nil {
		return err
	}
	if req.Response == nil || (req.Response.StatusCode != http.StatusTemporaryRedirect && req.Response.StatusCode != http.StatusPermanentRedirect) {
		return nil
	}
	from, to := via[0].URL, req.URL
	if sameHost(from, to) {
		return nil
	}
	return fmt.Errorf("%w: %s to %s", ErrCrossHostRedirect, from.Host, to.Host)
}

// sameHost reports whether a redirect from a to b stays on one host: the
// same hostname, ignoring case, and the same port once a default one is
// spelled out (80 for http, 443 for https), so https://h:443 is https://h; or
// an upgrade from http on its default port to https on its default port, so
// http://h and http://h:80 move to https://h.
func sameHost(a, b *url.URL) bool {
	if !strings.EqualFold(a.Hostname(), b.Hostname()) {
		return false
	}
	from, to := effectivePort(a), effectivePort(b)
	upgrade := a.Scheme == "http" && b.Scheme == schemeHTTPS && from == "80" && to == "443"
	return from == to || upgrade
}

// effectivePort is u's port, or its scheme's default when it names none.
func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if u.Scheme == schemeHTTPS {
		return "443"
	}
	return "80"
}

// RefuseDowngrades wraps next so that a request a client makes by following a
// redirect from https to plain http fails with ErrDowngradeRedirect, before
// anything is sent, whatever the client's own redirect policy. It is
// RefuseDowngradeRedirect for every client at once: main installs it over
// http.DefaultTransport, which every client that names no transport of its
// own reads, so one that sends a token (http.DefaultClient, a bare
// http.Client) cannot follow such a redirect with it. A transport sees a
// redirect's request by its Response, the redirect that caused it, which
// net/http sets only while following one.
//
// It judges each hop by the one before it, so it refuses any hop that leaves
// https, wherever in the chain: http to https to http too, which
// RefuseDowngradeRedirect, judging by the first request, follows. A request
// that reached an https hop carries what it carried there, and plain http is
// no place to send it on to. Loopback is no exception: a local https endpoint
// that redirects to its http twin is refused too.
func RefuseDowngrades(next http.RoundTripper) http.RoundTripper {
	return downgradeGuard{next: next}
}

type downgradeGuard struct{ next http.RoundTripper }

// RoundTrip implements http.RoundTripper.
func (g downgradeGuard) RoundTrip(req *http.Request) (*http.Response, error) {
	if from := req.Response; from != nil && from.Request != nil &&
		from.Request.URL.Scheme == schemeHTTPS && req.URL.Scheme != schemeHTTPS {
		if req.Body != nil {
			req.Body.Close() // a RoundTripper closes the body, on an error too
		}
		return nil, ErrDowngradeRedirect
	}
	return g.next.RoundTrip(req)
}

// Do executes the given HTTP request and returns the HTTP Response
func (c *HTTPClient) Do(doOptions *DoOptions) (*http.Response, error) {
	var body io.Reader
	if len(doOptions.Data) > 0 {
		body = bytes.NewBuffer(doOptions.Data)
	}

	ctx := httpContext.Background()
	ctx, cancel := httpContext.WithCancel(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, doOptions.Method, doOptions.Path, body)
	if err != nil {
		return nil, err
	}
	if len(doOptions.Data) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}

	for k, v := range doOptions.Headers {
		req.Header.Set(k, v)
	}

	doCtx := doOptions.Context
	if doCtx == nil {
		doCtx = httpContext.Background()
	}

	resp, err := ctxhttp.Do(doCtx, c.HTTPClient, req)
	if err != nil {
		return nil, errors.Wrap(chooseError(doCtx, err), "HTTP request failed")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return nil, newError(resp)
	}
	return resp, nil
}

// if error in context, return that instead of generic http error
func chooseError(ctx httpContext.Context, err error) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
		return err
	}
}

// Error is a custom HTTP error structure
type Error struct {
	Status  int
	Message string
}

func newError(resp *http.Response) *Error {
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return &Error{Status: resp.StatusCode, Message: fmt.Sprintf("cannot read body, err: %v", err)}
	}
	return &Error{Status: resp.StatusCode, Message: string(data)}
}

// Error implemented to match Error interface
func (e *Error) Error() string {
	return fmt.Sprintf("API error (%d): %s", e.Status, e.Message)
}
