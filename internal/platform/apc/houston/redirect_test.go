package houston

import (
	"errors"
	"net/http"
	"net/url"
	"testing"

	"github.com/astronomer/astro-cli/pkg/httputil"
	testUtil "github.com/astronomer/astro-cli/pkg/testing"
)

// Houston's client follows a redirect only on the same host: a login's body
// carries the password, and a followed 307 or 308 would resend it to another.
func TestHoustonClientFollowsOnlySameHostRedirects(t *testing.T) {
	testUtil.InitTestConfig(testUtil.SoftwarePlatform)
	check := NewHTTPClient().HTTPClient.CheckRedirect
	if check == nil {
		t.Fatal("the Houston client follows every redirect")
	}
	from, _ := url.Parse("https://houston.example.com/v1")
	elsewhere, _ := url.Parse("https://elsewhere.example.com/v1")
	if err := check(&http.Request{URL: elsewhere}, []*http.Request{{URL: from}}); !errors.Is(err, httputil.ErrCrossHostRedirect) {
		t.Errorf("a redirect to another host: %v, want ErrCrossHostRedirect", err)
	}
	same, _ := url.Parse("https://houston.example.com/v2")
	if err := check(&http.Request{URL: same}, []*http.Request{{URL: from}}); err != nil {
		t.Errorf("a redirect on the same host: %v", err)
	}
}
