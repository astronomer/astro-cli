package local

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/astronomer/astro-cli/cmd/cliout"
	"github.com/astronomer/astro-cli/internal/envresolve"
	"github.com/astronomer/astro-cli/internal/plan"
	"github.com/astronomer/astro-cli/pkg/envschema"
)

// jsonKeys is the top-level keys a value publishes, embedded structs
// flattened as encoding/json flattens them.
func jsonKeys(t reflect.Type) map[string]bool {
	keys := map[string]bool{}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return keys
	}
	for i := range t.NumField() {
		f := t.Field(i)
		tag, hasTag := f.Tag.Lookup("json")
		name, _, _ := strings.Cut(tag, ",")
		if name == "-" {
			continue
		}
		if f.Anonymous && (!hasTag || name == "") {
			for k := range jsonKeys(f.Type) {
				keys[k] = true
			}
			continue
		}
		if !f.IsExported() {
			continue
		}
		if name == "" {
			name = f.Name
		}
		keys[name] = true
	}
	return keys
}

// notAFailureObject are published shapes with a top-level "error" key that is
// not the object a failed command writes in place of its result: each is a
// result or a stream record that happens to carry a reason, and the failure
// itself is reported separately (the root's error object, or the exit status).
var notAFailureObject = map[string]string{
	"event":              "a stream record: a state or watch event carries the reason for its own failure; a start that fails ends the stream with the standard error object",
	"healthVersion":      "a section of the health report, never published alone: it says why it could not be read, and the report is one result",
	"healthImportErrors": "a section of the health report, never published alone: it says why it could not be read, and the report is one result",
	"healthDAGWarnings":  "a section of the health report, never published alone: it says why it could not be read, and the report is one result",
	"healthDAGStats":     "a section of the health report, never published alone: it says why it could not be read, and the report is one result",
	"TargetReport":       "a per-target result of check --target: error is why that target reached no verdict, and the exit status says so (2); a start-of-run refusal is the check-blocked object",
}

// Every published shape that says "error" at its top level is the error object:
// it carries code and kind too, so a script that branches on kind reads every
// failure the same way. A shape that reports an error some other way is named
// in notAFailureObject with the reason.
func TestEveryPublishedErrorShapeCarriesCodeAndKind(t *testing.T) {
	for _, c := range publishedPayloads {
		keys := jsonKeys(reflect.TypeOf(c.value))
		if !keys["error"] {
			continue
		}
		if _, ok := notAFailureObject[reflect.TypeOf(c.value).Name()]; ok {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			assert.True(t, keys["code"], "%s publishes error without code: embed cliout.ErrorObject, or add it to notAFailureObject with the reason", c.name)
			assert.True(t, keys["kind"], "%s publishes error without kind: embed cliout.ErrorObject, or add it to notAFailureObject with the reason", c.name)
		})
	}
}

func TestNotAFailureObjectExemptionsStillExist(t *testing.T) {
	published := map[string]bool{}
	for _, c := range publishedPayloads {
		published[reflect.TypeOf(c.value).Name()] = true
	}
	for name := range notAFailureObject {
		assert.True(t, published[name], "notAFailureObject exempts %q, which is not a published payload; drop the entry", name)
	}
}

func missingFixture() *plan.MissingEnvError {
	return &plan.MissingEnvError{
		Project: "/work/proj",
		Missing: []envresolve.Missing{{Section: envschema.SectionConnection, Name: "snowflake_default", EnvKey: "AIRFLOW_CONN_SNOWFLAKE_DEFAULT"}},
	}
}

func TestMissingEnvResolvesToEnvMissing(t *testing.T) {
	assert.Equal(t, KindEnvMissing, ProblemKinds.Of(missingFixture()))
	// Through the wrap a command may add.
	assert.Equal(t, KindEnvMissing, ProblemKinds.Of(errors.Join(errors.New("while starting"), missingFixture())))
}

// The start gate's payload is the error object, with the list besides.
func TestMissingEnvPayloadIsTheErrorObject(t *testing.T) {
	var out bytes.Buffer
	c := &cli{}
	err := c.reportBuildError(context.Background(), cliout.Renderer{Format: cliout.FormatJSON, Out: &out}, missingFixture())
	require.Error(t, err)
	assert.Equal(t, cliout.ExitFailure, cliout.ExitCode(context.Background(), err))

	var got map[string]any
	require.NoError(t, json.Unmarshal(out.Bytes(), &got), out.String())
	assert.Equal(t, "env_missing", got["kind"])
	assert.EqualValues(t, cliout.ExitFailure, got["code"])
	assert.NotEmpty(t, got["error"])
	assert.Equal(t, "/work/proj", got["project"])
	missing, ok := got["missing"].([]any)
	require.True(t, ok)
	require.Len(t, missing, 1)
	assert.Equal(t, "astro local env connection set snowflake_default --project", missing[0].(map[string]any)["set_command"])
}

// check cannot reach a verdict: the line it publishes is the error object too.
func TestCheckBlockedPublishesErrorCodeAndKind(t *testing.T) {
	d, out := targetDeps(t)
	_ = execute(t, d, "local", "check", "--target", "gcp", "-o", "json")
	var got struct {
		Event   string `json:"event"`
		Message string `json:"message"`
		Error   string `json:"error"`
		Code    int    `json:"code"`
		Kind    string `json:"kind"`
	}
	require.NoError(t, json.NewDecoder(out).Decode(&got), out.String())
	assert.Equal(t, "error", got.Event)
	assert.Contains(t, got.Message, "unknown target")
	assert.Equal(t, got.Message, got.Error)
	assert.Equal(t, 2, got.Code)
	assert.Equal(t, "usage", got.Kind)
}
