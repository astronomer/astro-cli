package ansi

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/astronomer/astro-cli/pkg/input"
)

// A label written through the guard a text renderer wraps stdout or stderr in
// (input.TerminalWriter, with its notices attached) is colored as one written
// to the stream itself; any other writer gets plain text.
func TestLabelsLookThroughTheTerminalGuard(t *testing.T) {
	t.Setenv(forceColor, "1")
	for name, w := range map[string]*os.File{"Output": Output, "Messages": Messages} {
		direct := WarningLabel(w)
		if !strings.Contains(direct, "\x1b[") {
			t.Fatalf("%s: FORCE_COLOR should color the label, got %q", name, direct)
		}
		guarded := &input.TerminalWriter{W: w}
		if got := WarningLabel(guarded); got != direct {
			t.Errorf("%s through a TerminalWriter: %q, want %q", name, got, direct)
		}
		if got := NoteLabel(input.WithNotices(guarded, &bytes.Buffer{})); got != NoteLabel(w) {
			t.Errorf("%s through a TerminalWriter with notices: %q, want %q", name, got, NoteLabel(w))
		}
	}
	if got := WarningLabel(&input.TerminalWriter{W: &bytes.Buffer{}}); got != "Warning:" {
		t.Errorf("a buffer behind the guard should get plain text, got %q", got)
	}
}
