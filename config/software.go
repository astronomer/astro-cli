package config

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/astronomer/astro-cli/pkg/printutil"
)

var noApply = "N/A"

// PrintSoftwareContext prints current context to stdOut
func (c *Context) PrintSoftwareContext(out io.Writer) error {
	context, err := c.GetContext()
	if err != nil && !errors.Is(err, errNotConnected) {
		return err
	}

	ctx := context.Domain
	if ctx == "" {
		ctx = noApply
	}

	workspace := context.Workspace
	if workspace == "" {
		workspace = noApply
	}
	tab := printutil.Table{
		Padding: []int{36, 36},
		Header:  []string{"CLUSTER", "WORKSPACE"},
	}

	tab.AddRow([]string{ctx, workspace}, false)
	tab.Print(out)

	return nil
}

// PrintCurrentSoftwareContext prints the current config context
func PrintCurrentSoftwareContext(out io.Writer) error {
	c, err := GetCurrentContext()
	if err != nil {
		return err
	}

	err = c.PrintSoftwareContext(out)
	if err != nil {
		return err
	}

	return nil
}

// GetSoftwareAPIURL returns full Software API Url for the provided Context
func (c *Context) GetSoftwareAPIURL() string {
	if c.Domain == localhostDomain || c.Domain == houstonDomain {
		return CFG.LocalHouston.GetString()
	}

	return fmt.Sprintf(
		"%s://houston.%s:%s/v1",
		apiProtocol(),
		c.Domain,
		apiPort(),
	)
}

// GetSoftwareAppURL returns full Houston API Url for the provided Context
func (c *Context) GetSoftwareAppURL() string {
	if c.Domain == localhostDomain || c.Domain == houstonDomain {
		return CFG.LocalHouston.GetString()
	}

	return fmt.Sprintf(
		"%s://app.%s",
		apiProtocol(),
		c.Domain,
	)
}

// GetSoftwareWebsocketURL returns full Houston websocket Url for the provided Context
func (c *Context) GetSoftwareWebsocketURL() string {
	if c.Domain == localhostDomain || c.Domain == houstonDomain {
		return CFG.LocalHouston.GetString()
	}

	return fmt.Sprintf(
		"%s://houston.%s:%s/ws",
		wsProtocol(),
		c.Domain,
		apiPort(),
	)
}

// wsProtocol is the global cloud.api.ws_protocol when it says ws, wss otherwise.
func wsProtocol() string {
	if strings.EqualFold(strings.TrimSpace(CFG.CloudWSProtocol.GetHomeOnlyString()), "ws") {
		return "ws"
	}
	return "wss"
}

// apiPort is the global cloud.api.port when it is a port number, 443 otherwise.
func apiPort() string {
	if n, err := strconv.Atoi(strings.TrimSpace(CFG.CloudAPIPort.GetHomeOnlyString())); err == nil && n >= 1 && n <= 65535 {
		return strconv.Itoa(n)
	}
	return "443"
}
