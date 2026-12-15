// Package telemetry turns OpenTelemetry exports from coding agents into one
// shared model, whatever agent sent them.
//
// It has three layers:
//
//  1. Transport (otlp.go) decodes an OTLP/HTTP request into generic Records.
//     It knows nothing about any agent.
//  2. A Provider (providers.go and providers/<name>) recognises one agent's
//     records and maps them to Observations. Each provider reads only the
//     attributes it names, so prompt and response text never leave it.
//  3. Observations (model.go) are the shared model. Events() turns them into
//     storage.TelemetryEvent rows.
package telemetry

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// Signal is the OTLP signal a record came from.
type Signal string

const (
	SignalLogs Signal = "logs"
)

// Resource is the OTLP resource that produced a record.
type Resource struct {
	Attrs Attrs
}

// Scope is the OTLP instrumentation scope of a record.
type Scope struct {
	Name    string
	Version string
}

// Record is one decoded OTLP item, flattened with its resource and scope.
type Record struct {
	Signal   Signal
	Resource Resource
	Scope    Scope
	Time     time.Time
	Body     string
	Attrs    Attrs
}

// Attrs holds attribute values as Go values: string, bool, int64, float64,
// []byte, []any or map[string]any.
type Attrs map[string]any

// Str returns the attribute as text. Numbers and booleans are formatted.
func (a Attrs) Str(key string) string {
	switch v := a[key].(type) {
	case string:
		return strings.TrimSpace(v)
	case bool:
		return strconv.FormatBool(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	default:
		return ""
	}
}

// Int returns the attribute as an integer. Some exporters send numbers as
// strings, so numeric strings are parsed too. ok is false when the value is
// missing or not a number.
func (a Attrs) Int(key string) (int64, bool) {
	switch v := a[key].(type) {
	case int64:
		return v, true
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		return int64(math.Round(v)), true
	case string:
		s := strings.TrimSpace(v)
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return n, true
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return int64(math.Round(f)), true
		}
	}
	return 0, false
}

// Float returns the attribute as a float, parsing numeric strings.
func (a Attrs) Float(key string) (float64, bool) {
	switch v := a[key].(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		return v, true
	case int64:
		return float64(v), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f, true
		}
	}
	return 0, false
}

// Bool returns the attribute as a boolean, parsing "true" and "false".
func (a Attrs) Bool(key string) (bool, bool) {
	switch v := a[key].(type) {
	case bool:
		return v, true
	case string:
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		return b, err == nil
	}
	return false, false
}
