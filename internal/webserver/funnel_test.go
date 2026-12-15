package webserver

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

const funnelIngestOnly = `
# Funnel on:
#     - https://machine.example.ts.net

https://machine.example.ts.net (Funnel on)
|-- /api/v1/ingest proxy http://127.0.0.1:45117/api/v1/ingest
`

const funnelBoth = `
https://machine.example.ts.net (Funnel on)
|-- /api/v1/otlp   proxy http://127.0.0.1:45117/api/v1/otlp
|-- /api/v1/ingest proxy http://127.0.0.1:45117/api/v1/ingest
`

func TestFunnelOTLPArgs(t *testing.T) {
	got := strings.Join(funnelOTLPArgs(funnelIngestOnly), " ")
	want := "funnel --bg --https=443 --set-path=/api/v1/otlp http://127.0.0.1:45117/api/v1/otlp"
	if got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}
	if args := funnelOTLPArgs(funnelBoth); args != nil {
		t.Fatalf("both published, got %v", args)
	}
	if args := funnelOTLPArgs("No serve config\n"); args != nil {
		t.Fatalf("no funnel, got %v", args)
	}
	// Another app's route on the same funnel is not Selfship's ingest.
	other := "https://machine.example.ts.net (Funnel on)\n|-- /api/v1/ingest proxy http://127.0.0.1:9000/hooks\n"
	if args := funnelOTLPArgs(other); args != nil {
		t.Fatalf("foreign route, got %v", args)
	}
	custom := "https://machine.example.ts.net:8443 (Funnel on)\n|-- /api/v1/ingest proxy http://127.0.0.1:45200/api/v1/ingest\n"
	got = strings.Join(funnelOTLPArgs(custom), " ")
	if got != "funnel --bg --https=8443 --set-path=/api/v1/otlp http://127.0.0.1:45200/api/v1/otlp" {
		t.Fatalf("custom port/addr args = %q", got)
	}
}

func TestEnsureFunnelOTLP(t *testing.T) {
	var logs bytes.Buffer
	s := New("127.0.0.1:0", nil, nil, slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	var calls []string
	s.tailscale = func(_ context.Context, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		if args[1] == "status" {
			return []byte(funnelIngestOnly), nil
		}
		return []byte("access denied"), errors.New("exit status 1")
	}
	s.ensureFunnelOTLP(context.Background())
	if len(calls) != 2 || !strings.Contains(calls[1], "--set-path=/api/v1/otlp") {
		t.Fatalf("calls = %v", calls)
	}
	if !strings.Contains(logs.String(), "funnel could not publish the telemetry path") || !strings.Contains(logs.String(), "access denied") {
		t.Fatalf("failure not logged:\n%s", logs.String())
	}

	logs.Reset()
	calls = nil
	s.tailscale = func(_ context.Context, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		return nil, errors.New("tailscale: not found")
	}
	s.ensureFunnelOTLP(context.Background())
	if len(calls) != 1 || !strings.Contains(logs.String(), "funnel otlp check skipped") {
		t.Fatalf("missing tailscale: calls=%v logs=%s", calls, logs.String())
	}
}
