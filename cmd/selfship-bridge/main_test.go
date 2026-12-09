package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestSkipEvaluationCapture(t *testing.T) {
	if skipCapture(nil) {
		// empty payload is always skipped
	} else {
		t.Fatal("empty payload should be skipped")
	}
	t.Setenv("SELFSHIP_EVALUATION", "1")
	if !skipCapture([]byte(`{"session_id":"eval"}`)) {
		t.Fatal("evaluation CLI output should not be captured")
	}
	os.Unsetenv("SELFSHIP_EVALUATION")
	if skipCapture([]byte(`{"session_id":"real"}`)) {
		t.Fatal("a normal hook payload should be posted")
	}
}

func TestSlimHermesPayload(t *testing.T) {
	in := []byte(`{"session_id":"s","profile":"investor","extra":{"model":"m","conversation_history":[{"role":"user","content":"huge"}]}}`)
	out := slimHermesPayload(in, "/Users/me/.hermes/profiles/investor")
	var raw map[string]any
	if err := json.Unmarshal(out, &raw); err != nil {
		t.Fatal(err)
	}
	if raw["hermes_home"] != "/Users/me/.hermes/profiles/investor" {
		t.Fatalf("home = %v", raw["hermes_home"])
	}
	if raw["session_id"] != "s" {
		t.Fatalf("session = %v", raw["session_id"])
	}
	extra, _ := raw["extra"].(map[string]any)
	if extra["model"] != "m" {
		t.Fatalf("extra = %v", extra)
	}
	if _, ok := extra["conversation_history"]; ok || strings.Contains(string(out), "huge") {
		t.Fatalf("history kept: %s", out)
	}
}
