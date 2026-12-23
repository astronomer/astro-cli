package houston

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

var (
	upgrader = websocket.Upgrader{}

	websocketServerRequestCount = 1
)

func websocketHandler(w http.ResponseWriter, r *http.Request) {
	c, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer c.Close()
	currCount := 0
	for {
		mt, message, err := c.ReadMessage()
		if err != nil {
			break
		}
		// simply write back what was read from the connection
		err = c.WriteMessage(mt, message)
		if err != nil {
			break
		}
		if currCount >= websocketServerRequestCount {
			break
		}
		currCount++
	}
}

func (s *Suite) TestBuildDeploymentLogsSubscribeRequest() {
	resp, err := BuildDeploymentLogsSubscribeRequest("test-id", "test-component", "test", time.Time{})
	s.NoError(err)
	s.Contains(resp, "test-id")
	s.Contains(resp, "test-component")
	s.Contains(resp, "test")
}

func (s *Suite) TestSubscribe() {
	// Create test server with the echo handler.
	srv := httptest.NewServer(http.HandlerFunc(websocketHandler))
	defer srv.Close()

	s.Run("success", func() {
		// Convert http://127.0.0.1 to ws://127.0.0.
		url := "ws" + strings.TrimPrefix(srv.URL, "http")

		err := Subscribe("test-token", url, `{"type": "test", "payload": {"data": {"log": {"log": "test"}}}}`)
		s.NoError(err)
	})
}

// The server drops the connection without a close frame, as the auth proxy can when a session ends.
func (s *Suite) TestSubscribeAuthorization() {
	tests := []struct {
		name              string
		token             string
		wantAuthorization []string
		wantPayload       map[string]any
	}{
		{name: "Houston JWT", token: "eyJhbGciOiJSUzI1NiJ9.e30.sig", wantAuthorization: []string{"eyJhbGciOiJSUzI1NiJ9.e30.sig"}, wantPayload: map[string]any{"authorization": "eyJhbGciOiJSUzI1NiJ9.e30.sig"}},
		{name: "auth proxy session token", token: "apcc_abc123", wantAuthorization: []string{"apcc_abc123"}, wantPayload: map[string]any{}},
		{name: "no token", token: "", wantAuthorization: nil, wantPayload: map[string]any{}},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			gotAuthorization := make(chan []string, 1)
			gotInit := make(chan map[string]any, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotAuthorization <- r.Header.Values("Authorization")
				c, err := upgrader.Upgrade(w, r, nil)
				if err != nil {
					return
				}
				var initMsg map[string]any
				_, message, _ := c.ReadMessage()
				json.Unmarshal(message, &initMsg)
				gotInit <- initMsg
				c.ReadMessage()
				c.NetConn().Close()
			}))
			defer srv.Close()

			out := captureStdout(s, func() {
				s.NoError(Subscribe(tt.token, "ws"+strings.TrimPrefix(srv.URL, "http"), `{"type":"start"}`))
			})

			s.Equal(tt.wantAuthorization, <-gotAuthorization)
			initMsg := <-gotInit
			s.Equal("connection_init", initMsg["type"])
			s.Equal(tt.wantPayload, initMsg["payload"])
			s.Contains(out, streamClosedMsg)
		})
	}
}

func (s *Suite) TestSubscribeDialFailure() {
	s.Run("401 at the upgrade", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer srv.Close()

		err := Subscribe("apcc_revoked", "ws"+strings.TrimPrefix(srv.URL, "http"), `{"type":"start"}`)
		s.ErrorIs(err, errTokenRejected)
	})

	s.Run("other refusal", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
		}))
		defer srv.Close()

		err := Subscribe("apcc_abc123", "ws"+strings.TrimPrefix(srv.URL, "http"), `{"type":"start"}`)
		s.ErrorContains(err, "dial: 502 Bad Gateway")
		s.NotErrorIs(err, errTokenRejected)
	})
}

func captureStdout(s *Suite, f func()) string {
	r, w, err := os.Pipe()
	s.Require().NoError(err)
	realStdout := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = realStdout }()
	f()
	w.Close()
	out, err := io.ReadAll(r)
	s.Require().NoError(err)
	return string(out)
}
