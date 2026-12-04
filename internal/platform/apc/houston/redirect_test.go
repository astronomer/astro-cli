package houston

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/astronomer/astro-cli/pkg/httputil"
	testUtil "github.com/astronomer/astro-cli/pkg/testing"
)

// Houston's own client never resends a request's body to another host: a
// login's POST carries the password, and a 307 or a 308 would send it on.
// A redirect on the same host is followed, body and all.
func TestHoustonClientKeepsABodyOnItsHost(t *testing.T) {
	testUtil.InitTestConfig(testUtil.SoftwarePlatform)
	var otherReached atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		otherReached.Store(true)
		w.WriteHeader(http.StatusOK)
	}))
	defer other.Close()
	var gotBody atomic.Value
	houston := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/elsewhere":
			http.Redirect(w, r, other.URL+"/v1", http.StatusTemporaryRedirect)
		case "/moved":
			http.Redirect(w, r, "/v1", http.StatusPermanentRedirect)
		default:
			b, _ := io.ReadAll(r.Body)
			gotBody.Store(string(b))
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer houston.Close()

	c := NewHTTPClient()
	post := func(path string) (*http.Response, error) {
		return c.Do(&httputil.DoOptions{Method: http.MethodPost, Path: houston.URL + path, Data: []byte(`{"password":"pw"}`), Headers: map[string]string{}})
	}

	_, err := post("/elsewhere")
	require.ErrorIs(t, err, httputil.ErrCrossHostRedirect)
	assert.False(t, otherReached.Load(), "the other host was sent the request")

	resp, err := post("/moved")
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, `{"password":"pw"}`, gotBody.Load())
}
