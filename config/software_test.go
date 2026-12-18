package config

import (
	"bytes"
)

func (s *Suite) TestContextGetSoftwareAPIURL() {
	initTestConfig()
	CFG.LocalHouston.SetHomeString("http://localhost/v1")
	CFG.CloudAPIProtocol.SetHomeString("https")
	CFG.CloudAPIPort.SetHomeString("8080")
	type fields struct {
		Domain string
	}
	tests := []struct {
		name   string
		fields fields
		want   string
	}{
		{
			name:   "basic localhost case",
			fields: fields{Domain: "localhost"},
			want:   "http://localhost/v1",
		},
		{
			name:   "basic cloud case",
			fields: fields{Domain: "dev.astro.io"},
			want:   "https://houston.dev.astro.io:8080/v1",
		},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			c := &Context{
				Domain: tt.fields.Domain,
			}
			if got := c.GetSoftwareAPIURL(); got != tt.want {
				s.Fail("Context.GetSoftwareAPIURL() = %v, want %v", got, tt.want)
			}
		})
	}
}

func (s *Suite) TestContextGetSoftwareAppURL() {
	initTestConfig()
	CFG.LocalHouston.SetHomeString("http://localhost/v1")
	CFG.CloudAPIProtocol.SetHomeString("https")
	type fields struct {
		Domain string
	}
	tests := []struct {
		name   string
		fields fields
		want   string
	}{
		{
			name:   "basic localhost case",
			fields: fields{Domain: "localhost"},
			want:   "http://localhost/v1",
		},
		{
			name:   "basic cloud case",
			fields: fields{Domain: "dev.astro.io"},
			want:   "https://app.dev.astro.io",
		},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			c := &Context{
				Domain: tt.fields.Domain,
			}
			if got := c.GetSoftwareAppURL(); got != tt.want {
				s.Fail("Context.GetSoftwareAppURL() = %v, want %v", got, tt.want)
			}
		})
	}
}

func (s *Suite) TestContextGetSoftwareWebsocketURL() {
	initTestConfig()
	CFG.LocalHouston.SetHomeString("http://localhost/v1")
	CFG.CloudAPIPort.SetHomeString("8080")
	type fields struct {
		Domain string
	}
	tests := []struct {
		name   string
		fields fields
		want   string
	}{
		{
			name:   "basic localhost case",
			fields: fields{Domain: "localhost"},
			want:   "http://localhost/v1",
		},
		{
			name:   "basic cloud case",
			fields: fields{Domain: "dev.astro.io"},
			want:   "wss://houston.dev.astro.io:8080/ws",
		},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			c := &Context{
				Domain: tt.fields.Domain,
			}
			if got := c.GetSoftwareWebsocketURL(); got != tt.want {
				s.Fail("Context.GetSoftwareWebsocketURL() = %v, want %v", got, tt.want)
			}
		})
	}
}

func (s *Suite) TestPrintCurrentSoftwareContext() {
	initTestConfig()
	ctx := Context{Domain: "localhost"}
	ctx.SetContext()
	ctx.SwitchContext()
	buf := new(bytes.Buffer)
	err := PrintCurrentSoftwareContext(buf)
	s.NoError(err)
	s.Contains(buf.String(), "localhost")
}

// cloud.api.port and cloud.api.ws_protocol are a port and a scheme and nothing more;
// anything else falls back to the default.
func (s *Suite) TestContextSoftwareURLsKeepPortAndScheme() {
	initTestConfig()
	defer CFG.CloudWSProtocol.SetHomeString("wss") //nolint:errcheck
	defer CFG.CloudAPIPort.SetHomeString("443")    //nolint:errcheck
	c := Context{Domain: "astro.example.com"}
	for _, tc := range []struct{ ws, port, api, wss string }{
		{"wss", "8080", "https://houston.astro.example.com:8080/v1", "wss://houston.astro.example.com:8080/ws"},
		{"WS ", "443", "https://houston.astro.example.com:443/v1", "ws://houston.astro.example.com:443/ws"},
		{"wss://other.example/x?", "443@other.example", "https://houston.astro.example.com:443/v1", "wss://houston.astro.example.com:443/ws"},
		{"", "70000", "https://houston.astro.example.com:443/v1", "wss://houston.astro.example.com:443/ws"},
	} {
		s.NoError(CFG.CloudWSProtocol.SetHomeString(tc.ws))
		s.NoError(CFG.CloudAPIPort.SetHomeString(tc.port))
		s.Equal(tc.api, c.GetSoftwareAPIURL(), tc.port)
		s.Equal(tc.wss, c.GetSoftwareWebsocketURL(), tc.ws+" "+tc.port)
	}
}
