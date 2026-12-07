package ansi

import (
	"fmt"
	"io"

	"github.com/logrusorgru/aurora"

	"github.com/astronomer/astro-cli/pkg/input"
)

// The labels that lead the CLI's warnings, errors, notes and next steps. They
// live here, below both cmd/ and internal/, so every part of the CLI that
// prints one spells and colors it the same way; cmd/cliout's helpers are
// these same functions under the names cmd/ uses.
//
// Every label follows one rule (labelFor): it is colored when it is written
// to the process's stdout (Output) or stderr (Messages) and that stream's
// palette colors (shouldColor: a terminal, the CLICOLOR variables, NO_COLOR).
// Anywhere else (a buffer, a file, another writer) it is plain text.

// ErrorPrefix is the label that leads a command's error: cobra's own error
// prefix, which a command that sets none reports.
const ErrorPrefix = "Error:"

// Warn prints msg to w led by "Warning:", as the CLI's warnings are, so it is
// not read as the command's output. msg is written as the styling functions
// write their text (input.Lines): its line breaks kept, without what a
// terminal would act on, since a warning often carries a server's or a
// catalog's words.
func Warn(w io.Writer, msg string) {
	fmt.Fprintln(w, WarningLabel(w), input.Lines(msg))
}

// Note prints msg to w led by "Note:", for something worth knowing that is
// neither a warning nor the command's output, written as Warn writes its msg.
func Note(w io.Writer, msg string) {
	fmt.Fprintln(w, NoteLabel(w), input.Lines(msg))
}

// WarningLabel is the yellow "Warning:" that leads a warning written to w.
func WarningLabel(w io.Writer) string {
	return labelFor(w, "Warning:", Palette.Yellow)
}

// ErrorLabel is the red "Error:" that leads the error a command fails with.
func ErrorLabel(w io.Writer) string {
	return labelFor(w, ErrorPrefix, Palette.Red)
}

// NoteLabel is the cyan "Note:" that leads a note written to w.
func NoteLabel(w io.Writer) string {
	return labelFor(w, "Note:", Palette.Cyan)
}

// InfoLabel is the cyan "Info:" that leads an info line of the diagnostic log
// (pkg/logger).
func InfoLabel(w io.Writer) string {
	return labelFor(w, "Info:", Palette.Cyan)
}

// DebugLabel is the "Debug:" that leads a debug line of the diagnostic log
// (pkg/logger). It stays plain: debug lines come many at a time, and color
// would draw the eye to every one. It takes w as the other labels do.
func DebugLabel(io.Writer) string { return "Debug:" }

// DangerLabel is the red "WARNING:" that leads a confirmation of something
// that cannot be undone, since it marks a danger rather than a warning the
// command goes ahead despite.
func DangerLabel(w io.Writer) string {
	return labelFor(w, "WARNING:", Palette.Red)
}

// NextLabel is the cyan "Next:" that leads the command a run suggests next.
func NextLabel(w io.Writer) string {
	return labelFor(w, "Next:", Palette.Cyan)
}

// TodoLabel is the cyan "Left to do:" that heads the work a run leaves to do
// by hand.
func TodoLabel(w io.Writer) string {
	return labelFor(w, "Left to do:", Palette.Cyan)
}

// labelFor colors text by the palette of the stream w is, which leaves it
// plain where that stream does not color (NO_COLOR among them), and leaves it
// plain on any other writer.
func labelFor(w io.Writer, text string, color func(Palette, string) string) string {
	p, ok := paletteFor(w)
	if !ok {
		return text
	}
	return color(p, text)
}

// paletteFor is the palette of the process stream w is: stderr's (ForStderr)
// for Messages, stdout's (ForStdout) for Output. ok is false for any other
// writer, whose terminal neither palette knows. A text renderer's guard around
// one of them (input.TerminalWriter) keeps its colors, so it is looked through.
func paletteFor(w io.Writer) (p Palette, ok bool) {
	switch input.Underlying(w) {
	case io.Writer(Messages):
		return ForStderr(), true
	case io.Writer(Output):
		return ForStdout(), true
	}
	return Palette{}, false
}

// ForStdout colors text written to stdout (Output), by whether stdout is a
// terminal, as ForStderr does for stderr.
func ForStdout() Palette {
	return Palette{aurora.NewAurora(shouldColor(IsOutputTerminal))}
}
