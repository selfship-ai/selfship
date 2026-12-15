// Package all registers every built-in telemetry provider. Import it for its
// side effect where OpenTelemetry exports are received.
package all

import (
	_ "github.com/selfship-ai/selfship/pkg/telemetry/providers/claudecode"
)
