package cliout

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/fatih/color"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A json-only value is legal on a streaming surface, where the caller has
// established the format before it gets here.
func TestEmitWithNoTextRendererWritesJSON(t *testing.T) {
	var out bytes.Buffer
	r := Renderer{Format: FormatJSON, Out: &out}

	require.NoError(t, r.Emit(map[string]string{"k": "v"}, nil))
	assert.JSONEq(t, `{"k":"v"}`, out.String())
}

// And reaching text mode with one is a programming error that says so.
//
// The alternative, returning nil, is what the first version of this did. It
// looks harmless and is not: `astro local list` in text mode would print an
// empty table and exit 0, telling a human nothing, and no test would fail.
// The loud version is the whole guarantee, so it needs a test of its own —
// without one, reverting the panic to a silent return breaks nothing.
func TestEmitPanicsInTextModeWithNoTextRenderer(t *testing.T) {
	var out bytes.Buffer
	r := Renderer{Format: FormatText, Out: &out}

	assert.PanicsWithValue(t,
		"Renderer.Emit: text mode with no text renderer — this value is "+
			"json-only, so the caller must not reach here in text mode. The "+
			"branch on r.Format == FormatJSON around a streaming Emit is what "+
			"prevents it.",
		func() { _ = r.Emit(map[string]string{"k": "v"}, nil) })

	assert.Empty(t, out.String(), "nothing should reach the writer")
}

// A Format that is neither text nor json never came through a flag
// AddOutputFlag bound: "" is a variable no flag was bound to, and an extra
// (yaml, dotenv) is the command's to map before it builds a Renderer. Both
// are programming errors, and rendering them as text would hide one behind
// exit 0, so every door panics on them, with a text renderer or without, and
// for a Lazy too, before anything reaches the writer or the observer.
func TestEmitPanicsOnAFormatThatIsNeitherTextNorJSON(t *testing.T) {
	text := func(w io.Writer) error {
		_, err := io.WriteString(w, "rendered")
		return err
	}
	observed := 0
	EmitObserver = func(any) { observed++ }
	t.Cleanup(func() { EmitObserver = nil })
	for _, f := range []Format{"", "yaml", "dotenv", "xml"} {
		var out bytes.Buffer
		r := Renderer{Format: f, Out: &out}
		assert.Panics(t, func() { _ = r.Emit("v", text) }, "Emit, format %q", f)
		assert.Panics(t, func() { _ = r.EmitEvent("v", text) }, "EmitEvent, format %q", f)
		assert.Panics(t, func() { _ = r.Emit(Lazy(func() any { return "v" }), text) }, "a Lazy, format %q", f)
		assert.Empty(t, out.String(), "format %q: nothing should reach the writer", f)
	}
	assert.Zero(t, observed, "nothing should reach the observer")
}

// The ordinary path still runs the text renderer over the same value.
func TestEmitTextModeRunsTheRenderer(t *testing.T) {
	var out bytes.Buffer
	r := Renderer{Format: FormatText, Out: &out}

	require.NoError(t, r.Emit("ignored", func(w io.Writer) error {
		_, err := io.WriteString(w, "rendered")
		return err
	}))
	assert.Equal(t, "rendered", out.String())
}

// layoutCase is a result with what the json layouts have to keep intact:
// nesting, a list, and characters an HTML-escaping encoder would rewrite.
type layoutCase struct {
	Items []layoutItem `json:"items"`
}

type layoutItem struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

var layoutValue = layoutCase{Items: []layoutItem{{Name: "a<b>&c", URL: "https://example.com/?x=1&y=2"}}}

const layoutLine = `{"items":[{"name":"a<b>&c","url":"https://example.com/?x=1&y=2"}]}` + "\n"

// Off a terminal a result is one compact line, and the bytes are the
// contract a script reads: no indentation, no HTML escaping, one trailing
// newline. A buffer is never a terminal, so the zero Style lands here.
func TestEmitResultIsCompactOffATerminal(t *testing.T) {
	for _, style := range []Style{StyleAuto, StyleCompact} {
		var out bytes.Buffer
		require.NoError(t, Renderer{Format: FormatJSON, Out: &out, Style: style}.Emit(layoutValue, nil))
		assert.Equal(t, layoutLine, out.String(), "style %d", style)
	}
}

// On a terminal it is indented two spaces, and colored unless color is off.
// Only whitespace and color change: the same value decodes from each.
func TestEmitResultIsIndentedOnATerminal(t *testing.T) {
	var out bytes.Buffer
	require.NoError(t, Renderer{Format: FormatJSON, Out: &out, Style: StyleIndented}.Emit(layoutValue, nil))
	assert.Equal(t, `{
  "items": [
    {
      "name": "a<b>&c",
      "url": "https://example.com/?x=1&y=2"
    }
  ]
}
`, out.String())

	var colored bytes.Buffer
	require.NoError(t, Renderer{Format: FormatJSON, Out: &colored, Style: StyleColor}.Emit(layoutValue, nil))
	assert.Contains(t, colored.String(), "\x1b[", "StyleColor writes ANSI color")
	assert.Equal(t, out.String(), ansiEscape.ReplaceAllString(colored.String(), ""),
		"with the color stripped, StyleColor is StyleIndented byte for byte")
}

var ansiEscape = regexp.MustCompile("\x1b\\[[0-9;]*m")

// Off a terminal a stream is NDJSON: each event is one compact line, and a
// result after the events (the error object that ends a failed start) is one
// more line of it.
func TestEmitEventIsOneLineOffATerminal(t *testing.T) {
	for _, style := range []Style{StyleAuto, StyleCompact} {
		var out bytes.Buffer
		r := Renderer{Format: FormatJSON, Out: &out, Style: style}
		require.NoError(t, r.EmitEvent(layoutValue, nil))
		require.NoError(t, r.EmitEvent(layoutValue, nil))
		require.NoError(t, r.Emit(layoutValue, nil))
		assert.Equal(t, layoutLine+layoutLine+layoutLine, out.String(), "style %d", style)
	}
}

// On a terminal an event is laid out as a result is: indented, and colored
// unless color is off. A result after the events takes the same layout, so
// the run reads as one sequence of objects, which a json.Decoder reads back.
func TestEmitEventIsIndentedOnATerminal(t *testing.T) {
	var indented bytes.Buffer
	r := Renderer{Format: FormatJSON, Out: &indented, Style: StyleIndented}
	require.NoError(t, r.EmitEvent(layoutValue, nil))
	require.NoError(t, r.Emit(layoutValue, nil))
	var result bytes.Buffer
	require.NoError(t, Renderer{Format: FormatJSON, Out: &result, Style: StyleIndented}.Emit(layoutValue, nil))
	assert.Equal(t, result.String()+result.String(), indented.String(), "an event is laid out as a result is")

	var colored bytes.Buffer
	require.NoError(t, Renderer{Format: FormatJSON, Out: &colored, Style: StyleColor}.EmitEvent(layoutValue, nil))
	assert.Contains(t, colored.String(), "\x1b[", "StyleColor colors an event")
	assert.Equal(t, result.String(), ansiEscape.ReplaceAllString(colored.String(), ""),
		"with the color stripped, a colored event is the indented one byte for byte")

	dec := json.NewDecoder(&indented)
	for i := range 2 {
		var got layoutCase
		require.NoError(t, dec.Decode(&got), "object %d", i)
		assert.Equal(t, layoutValue, got)
	}
}

// EmitEvent's text mode is Emit's: the renderer, over the same value.
func TestEmitEventTextModeRunsTheRenderer(t *testing.T) {
	var out bytes.Buffer
	require.NoError(t, Renderer{Format: FormatText, Out: &out}.EmitEvent("ignored", func(w io.Writer) error {
		_, err := io.WriteString(w, "rendered")
		return err
	}))
	assert.Equal(t, "rendered", out.String())
}

// Both doors are watched.
func TestEmitObserverSeesResultsAndEvents(t *testing.T) {
	var seen []any
	EmitObserver = func(v any) { seen = append(seen, v) }
	t.Cleanup(func() { EmitObserver = nil })

	r := Renderer{Format: FormatJSON, Out: io.Discard}
	require.NoError(t, r.Emit("result", nil))
	require.NoError(t, r.EmitEvent("event", nil))
	assert.Equal(t, []any{"result", "event"}, seen)
}

// StyleFor decides from the writer: anything that is not a terminal is
// compact, which is what keeps every test, pipe and redirect on one line.
func TestStyleForIsCompactOffATerminal(t *testing.T) {
	assert.Equal(t, StyleCompact, StyleFor(&bytes.Buffer{}))

	f, err := os.CreateTemp(t.TempDir(), "out")
	require.NoError(t, err)
	t.Cleanup(func() { f.Close() })
	assert.Equal(t, StyleCompact, StyleFor(f), "a regular file is not a terminal")
}

// On a terminal a person reads json indented, and colored unless color is
// off; a coding agent reads it compact there too, since some run commands in
// a pseudo-terminal, which passes the terminal test.
func TestStyleOnATerminalIsCompactForAnAgent(t *testing.T) {
	t.Run("a person", func(t *testing.T) {
		setAgent(t, false)
		setNoColor(t, false)
		assert.Equal(t, StyleColor, styleFor(true, ""))
		setNoColor(t, true)
		assert.Equal(t, StyleIndented, styleFor(true, ""), "color off")
		assert.Equal(t, StyleCompact, styleFor(false, ""), "off a terminal")
	})
	t.Run("an agent", func(t *testing.T) {
		setAgent(t, true)
		setNoColor(t, false)
		assert.Equal(t, StyleCompact, styleFor(true, ""))
		assert.Equal(t, StyleCompact, styleFor(false, ""))
	})
}

// The agent is recognized by telemetry's markers, read from the environment,
// and StyleFor's decision consults that, not a stand-in. TestMain clears
// every marker, so the person's case here does not depend on the host.
func TestAnAgentMarkerMakesATerminalCompact(t *testing.T) {
	setNoColor(t, false)
	assert.Equal(t, StyleColor, styleFor(true, ""), "no marker: a person")

	t.Setenv("CLAUDECODE", "1")
	assert.Equal(t, StyleCompact, styleFor(true, ""), "CLAUDECODE marks an agent")

	t.Setenv("CLAUDECODE", "")
	t.Setenv("AI_AGENT", "github_copilot_vscode_agent")
	assert.Equal(t, StyleCompact, styleFor(true, ""), "the AI_AGENT convention marks an agent")
}

// ASTRO_JSON_STYLE wins over both the terminal test and agent detection, for
// whoever they guess wrong about. Any other value leaves the decision to them.
func TestJSONStyleEnvOverridesDetection(t *testing.T) {
	setNoColor(t, false)
	for _, agent := range []bool{false, true} {
		setAgent(t, agent)
		for _, terminal := range []bool{false, true} {
			assert.Equal(t, StyleCompact, styleFor(terminal, "compact"), "compact, agent=%v terminal=%v", agent, terminal)
			assert.Equal(t, StyleCompact, styleFor(terminal, " Compact "), "case and spaces do not matter")
		}
		assert.Equal(t, StyleColor, styleFor(true, "pretty"), "pretty on a terminal, agent=%v", agent)
		assert.Equal(t, StyleIndented, styleFor(false, "pretty"), "pretty off a terminal is not colored, agent=%v", agent)
	}

	setAgent(t, false)
	setNoColor(t, true)
	assert.Equal(t, StyleIndented, styleFor(true, "pretty"), "pretty with color off")

	setNoColor(t, false)
	assert.Equal(t, StyleColor, styleFor(true, "yaml"), "an unknown value is ignored")
}

// A value StyleFor does not take is ignored, with one warning a run on the
// Renderer's stderr. A good value, or none, says nothing.
func TestABadJSONStyleWarnsOnce(t *testing.T) {
	ResetWarnOnce()
	t.Cleanup(ResetWarnOnce)
	var out, errOut bytes.Buffer
	r := Renderer{Format: FormatJSON, Out: &out, Err: &errOut}

	t.Setenv(JSONStyleEnv, "pretty")
	require.NoError(t, r.Emit(layoutValue, nil))
	assert.Empty(t, errOut.String(), "a good value says nothing")

	t.Setenv(JSONStyleEnv, "yaml")
	require.NoError(t, r.Emit(layoutValue, nil))
	require.NoError(t, r.EmitEvent(layoutValue, nil))
	assert.Equal(t, 1, strings.Count(errOut.String(), JSONStyleEnv+" must be compact or pretty, not \"yaml\""),
		"one warning a run:\n%s", errOut.String())
}

func setAgent(t *testing.T, agent bool) {
	t.Helper()
	prev := agentReads
	agentReads = func() bool { return agent }
	t.Cleanup(func() { agentReads = prev })
}

func setNoColor(t *testing.T, off bool) {
	t.Helper()
	prev := color.NoColor
	color.NoColor = off
	t.Cleanup(func() { color.NoColor = prev })
}
