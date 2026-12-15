package claudecode_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/selfship-ai/selfship/pkg/storage"
	"github.com/selfship-ai/selfship/pkg/telemetry"
	"github.com/selfship-ai/selfship/pkg/telemetry/providers/claudecode"
)

const sessionID = "11111111-1111-4111-8111-111111111111"

// The fixture is a real Claude Code 2.1.345 export with every identity
// value and id replaced by a fake.
func fixtureRecords(t *testing.T) []telemetry.Record {
	t.Helper()
	b, err := os.ReadFile("testdata/logs.json")
	if err != nil {
		t.Fatal(err)
	}
	recs, err := telemetry.DecodeLogs(b, telemetry.EncodingJSON)
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

func TestFixtureMapsToSharedModel(t *testing.T) {
	res := telemetry.Observe(fixtureRecords(t))
	if res.Unmatched != 0 || res.Failed != 0 {
		t.Fatalf("unmatched %d failed %d", res.Unmatched, res.Failed)
	}
	if len(res.Providers) != 1 || res.Providers[0] != claudecode.Name {
		t.Fatalf("providers = %v", res.Providers)
	}
	if len(res.Observations) != 10 {
		t.Fatalf("observations = %d, want one per record", len(res.Observations))
	}

	var calls, decisions, results int
	for _, o := range res.Observations {
		if o.Keys.Tool != "claude_code" || o.Keys.SessionID != sessionID {
			t.Fatalf("keys = %+v", o.Keys)
		}
		// Identity rides on every event, including startup and MCP noise.
		id := o.Identity
		if id == nil || id.AuthKind != telemetry.AuthUser || id.AccountID != "user_01TESTACCOUNT0000000000" ||
			id.Email != "dev@example.com" || id.OrgID == "" || id.APIProvider != "firstParty" ||
			id.Plan != "team" || id.TerminalType != "claude-desktop" {
			t.Fatalf("identity = %+v", id)
		}
		if o.At.IsZero() {
			t.Fatal("event time missing")
		}
		if o.APICall != nil {
			calls++
		}
		if o.ToolDecision != nil {
			decisions++
			if o.ToolDecision.Decision != "accept" || o.ToolDecision.ToolName != "Bash" || o.Keys.ToolCallID == "" {
				t.Fatalf("decision = %+v keys %+v", o.ToolDecision, o.Keys)
			}
		}
		if r := o.ToolResult; r != nil {
			results++
			// success and duration_ms arrive as strings.
			if !r.Success || r.DurationMs != 86 {
				t.Fatalf("tool result = %+v", r)
			}
		}
		if (o.APICall != nil || o.ToolDecision != nil) != (o.DedupeKey != "") {
			t.Fatalf("dedupe key on wrong observation: %+v", o)
		}
	}
	if calls != 3 || decisions != 1 || results != 1 {
		t.Fatalf("calls %d decisions %d results %d", calls, decisions, results)
	}
}

func TestFixtureIntoStorage(t *testing.T) {
	st, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	events := telemetry.Events(telemetry.Observe(fixtureRecords(t)).Observations)
	now := time.Now()

	// Telemetry first: the hook has not stored the session yet.
	if _, err := st.ApplyTelemetry(events, now); err != nil {
		t.Fatal(err)
	}
	// The exporter retries the same batch.
	if _, err := st.ApplyTelemetry(events, now); err != nil {
		t.Fatal(err)
	}
	rowid, err := st.UpsertSession(storage.Session{Tool: "claude_code", SessionID: sessionID, Status: "completed"})
	if err != nil {
		t.Fatal(err)
	}
	sess, _ := st.GetSession("claude_code", sessionID)
	if sess.HumanID != "user_01TESTACCOUNT0000000000" {
		t.Fatalf("human_id = %q", sess.HumanID)
	}
	tel, err := st.GetSessionTelemetry(rowid)
	if err != nil {
		t.Fatal(err)
	}
	want := storage.SessionTelemetry{
		AccountUUID: "00000000-0000-4000-8000-000000000001", Email: "dev@example.com",
		OrgID: "00000000-0000-4000-8000-000000000002", TerminalType: "claude-desktop",
		APIProvider: "firstParty", Plan: "team", SeatType: "premium",
		CostMicros: 325758, InputTokens: 991, OutputTokens: 375,
		CacheReadTokens: 61177, CacheCreationTokens: 38291, APIRequests: 3,
	}
	want.LastSeenAt = tel.LastSeenAt
	if *tel != want || tel.LastSeenAt == "" {
		t.Fatalf("telemetry = %+v\nwant        %+v", *tel, want)
	}
}

func TestContentNeverLeavesProvider(t *testing.T) {
	secret := "please deploy with password hunter2"
	rec := telemetry.Record{
		Resource: telemetry.Resource{Attrs: telemetry.Attrs{"service.name": "claude-code"}},
		Attrs: telemetry.Attrs{
			"event.name": "user_prompt", "session.id": sessionID,
			"prompt": secret, "prompt_text": secret, "response": secret,
			"tool_parameters": secret, "user.account_id": "user_x",
		},
	}
	res := telemetry.Observe([]telemetry.Record{rec})
	b, _ := json.Marshal(res.Observations)
	b2, _ := json.Marshal(telemetry.Events(res.Observations))
	if strings.Contains(string(b)+string(b2), "hunter2") {
		t.Fatal("prompt content reached the shared model")
	}
}

func TestSlackSessionsDoNotNameAPerson(t *testing.T) {
	rec := telemetry.Record{
		Resource: telemetry.Resource{Attrs: telemetry.Attrs{"service.name": "claude-code"}},
		Attrs: telemetry.Attrs{
			"event.name": "api_request", "session.id": sessionID, "event.sequence": int64(1),
			"event.timestamp": "2026-12-15T07:26:20.447Z",
			"app.entrypoint":  "claude-in-slack", "user.account_id": "agent_shared",
			"user.email": "bot@example.com", "organization.id": "org-1",
			"cost_usd": 0.25, "input_tokens": "10",
		},
	}
	res := telemetry.Observe([]telemetry.Record{rec})
	if got := res.Observations[0].Identity.AuthKind; got != telemetry.AuthAgent {
		t.Fatalf("auth kind = %q", got)
	}
	ev := telemetry.Events(res.Observations)[0]
	if ev.AccountID != "" || ev.Email != "" || ev.OrgID != "org-1" || ev.Entrypoint != "claude-in-slack" {
		t.Fatalf("event = %+v", ev)
	}
	// cost_usd is used when cost_usd_micros is missing; string tokens parse.
	if ev.CostMicros != 250000 || ev.InputTokens != 10 || ev.APIRequests != 1 {
		t.Fatalf("counters = %+v", ev)
	}
}

func TestBodyFallbackAndMissingSession(t *testing.T) {
	scope := telemetry.Scope{Name: "com.anthropic.claude_code.events"}
	withBody := telemetry.Record{
		Scope: scope, Body: "claude_code.api_error",
		Attrs: telemetry.Attrs{"session.id": sessionID, "event.sequence": "5", "event.timestamp": "2026-12-15T07:26:20Z"},
	}
	noSession := telemetry.Record{Scope: scope, Attrs: telemetry.Attrs{"event.name": "api_request"}}
	other := telemetry.Record{Resource: telemetry.Resource{Attrs: telemetry.Attrs{"service.name": "codex"}}}

	res := telemetry.Observe([]telemetry.Record{withBody, noSession, other})
	if res.Unmatched != 1 || len(res.Observations) != 1 {
		t.Fatalf("result = %+v", res)
	}
	o := res.Observations[0]
	if o.APICall == nil || o.APICall.Status != telemetry.APICallError || o.Identity.AuthKind != telemetry.AuthNone {
		t.Fatalf("observation = %+v", o)
	}
	if ev := telemetry.Events(res.Observations)[0]; ev.APIErrors != 1 || ev.APIRequests != 0 {
		t.Fatalf("event = %+v", ev)
	}
}
