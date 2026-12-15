package webserver

import (
	"testing"

	"github.com/selfship-ai/selfship/pkg/storage"
)

func TestApplySessionTelemetry(t *testing.T) {
	page := sessionPage{RunBy: "user_01HOOK"}
	applySessionTelemetry(&page, nil)
	applySessionTelemetry(&page, &storage.SessionTelemetry{})
	if page.RunBy != "user_01HOOK" || page.Cost != "" {
		t.Fatalf("no telemetry changed the page: %+v", page)
	}

	applySessionTelemetry(&page, &storage.SessionTelemetry{
		Email: "dev@example.com", Entrypoint: "remote", CostMicros: 325758,
		InputTokens: 991, CacheCreationTokens: 38291, OutputTokens: 375, CacheReadTokens: 61177,
		APIRequests: 3, LastSeenAt: "2026-12-15T07:26:20Z",
	})
	if page.RunBy != "dev@example.com" || page.Entrypoint != "remote" || page.Cost != "$0.33" {
		t.Fatalf("page = %+v", page)
	}
	if page.Tokens != "39,282 in · 375 out · 61,177 cache read" {
		t.Fatalf("tokens = %q", page.Tokens)
	}
}

func TestGroupDigits(t *testing.T) {
	for n, want := range map[int64]string{0: "0", 999: "999", 1000: "1,000", 1234567: "1,234,567", -4500: "-4,500"} {
		if got := groupDigits(n); got != want {
			t.Fatalf("%d: %q", n, got)
		}
	}
}
