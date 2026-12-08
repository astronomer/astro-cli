package plan

import (
	"fmt"
	"strings"

	"github.com/astronomer/astro-cli/internal/envresolve"
	"github.com/astronomer/astro-cli/internal/localenv"
	"github.com/astronomer/astro-cli/pkg/envschema"
)

// MissingEnvError reports that the project declares required environment
// values this machine has no source for. It is the clone-and-run gate: its
// message names each missing value and the exact `astro local env <noun> set`
// command that fills it, and Payload backs the same report in --output json.
// cmd decides how to render it. `run` and `shell --with-workspace` return it
// too, for the workspace values they could not fetch.
type MissingEnvError struct {
	Project string
	Missing []envresolve.Missing
	// Next replaces the message's closing line. Empty keeps a start's
	// `--allow-missing` advice.
	Next string
}

func (e *MissingEnvError) Error() string {
	var b strings.Builder
	values := "values"
	if len(e.Missing) == 1 {
		values = "value"
	}
	fmt.Fprintf(&b, "this project is missing %d %s that pyproject.toml requires and this machine does not set:\n", len(e.Missing), values)
	for _, m := range e.Missing {
		fmt.Fprintf(&b, "  - %s %s\n", sectionLabel(m.Section), m.Name)
		if m.SourceNote != "" {
			fmt.Fprintf(&b, "      %s\n", m.SourceNote)
		}
		fmt.Fprintf(&b, "      provide it:  %s\n", setHint(&m))
	}
	if e.Next == "" {
		b.WriteString("provide them and run astro local start again, or run astro local start --allow-missing to start without them")
	} else {
		b.WriteString(e.Next)
	}
	return b.String()
}

// MissingValue is one unset value in a MissingPayload: what the resolver
// looked for, plus the exact command that would supply it.
type MissingValue struct {
	envresolve.Missing
	SetCommand string `json:"set_command"`
}

// MissingPayload is the --output json shape a start blocked on unset values
// publishes: the same data the message renders, structured for a coding
// agent to act on.
//
// Declared at package level rather than inside Payload so it is a type the
// schema pins in cmd/local can hold. Its own doc says it is for an agent to
// act on, which makes it exactly the kind of shape that must not drift
// unnoticed.
//
// It is the error object every failure publishes, error, code and kind first,
// with the project and the list besides, so a consumer that reads only those
// three keys reads it as it reads any other failure. Code and Kind come from
// the caller, derived from the error the run returns (cmd/local's
// reportBuildError): plan does not know the exit status or the kind table, and
// a payload that guessed them could drift from what the run exits with.
type MissingPayload struct {
	Error string `json:"error"`
	// Code is the process exit status the failure ends with.
	Code int `json:"code"`
	// Kind is the stable name for this failure, env_missing: the name
	// astro local check publishes for each such value.
	Kind    string         `json:"kind"`
	Project string         `json:"project"`
	Missing []MissingValue `json:"missing"`
}

// Payload is the --output json shape: the same data the message renders, plus
// the set command per value, structured for a coding agent to act on. code and
// kind are the exit status and the failure's name, which only the caller knows;
// taking them here means no payload is built without them.
func (e *MissingEnvError) Payload(code int, kind string) MissingPayload {
	out := make([]MissingValue, 0, len(e.Missing))
	for i := range e.Missing {
		out = append(out, MissingValue{Missing: e.Missing[i], SetCommand: setHint(&e.Missing[i])})
	}
	return MissingPayload{
		Error:   "this project is missing values that pyproject.toml requires and this machine does not set",
		Code:    code,
		Kind:    kind,
		Project: e.Project,
		Missing: out,
	}
}

// setHint is the one hint form for every kind: the exact `astro local env <noun> set`
// command, scoped to the project (the default scope, so a copy-paste lands
// where the resolver looked).
//
// The noun comes from localenv rather than a switch here, so this hint and the
// command tree it names are renamed together or not at all.
func setHint(m *envresolve.Missing) string {
	noun := localenv.Noun(localenv.KindForSection(m.Section))
	return "astro local env " + noun + " set " + m.Name + " --project"
}

// SetCommand is the exact command that provides m, the one the start gate's
// message and payload name.
func SetCommand(m *envresolve.Missing) string {
	return setHint(m)
}

// sectionLabel is the human word for a schema section.
func sectionLabel(s envschema.Section) string {
	if noun := localenv.Noun(localenv.KindForSection(s)); noun != "" {
		return noun
	}
	return string(s)
}
