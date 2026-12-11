package inference

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDecisionProviderRegistry(t *testing.T) {
	ps := DecisionProviders()
	if len(ps) < 2 {
		t.Fatalf("providers = %d, want at least 2", len(ps))
	}
	ts, ok := LookupDecisionProvider("typesafe")
	if !ok || ts.DefaultModel() != JevModel || !ts.SupportsModel(JevModel) || ts.EnvKey() != "TYPESAFE_API_KEY" {
		t.Fatalf("typesafe provider = %+v ok=%v", ts, ok)
	}
	or, ok := LookupDecisionProvider("OpenRouter")
	if !ok || or.DefaultModel() != OpenRouterJevModel || !or.SupportsModel(OpenRouterJevModel) || or.EnvKey() != "OPENROUTER_API_KEY" {
		t.Fatalf("openrouter provider = %+v ok=%v", or, ok)
	}
	if or.SupportsModel("unknown-model") {
		t.Fatal("openrouter should reject unknown model")
	}
	if _, err := NewChoiceClient("unknown", "k", ""); err == nil {
		t.Fatal("unknown provider should fail")
	}
	if _, err := NewChoiceClient(ProviderOpenRouter, "k", "bad-model"); err == nil {
		t.Fatal("unsupported model should fail")
	}
}

func TestOpenRouterDecisionChoice(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sk-or-1" {
			t.Errorf("auth = %q", r.Header.Get("Authorization"))
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(`{"answers":{"label":{"type":"choice","choice":"yes","confidence":0.92,"probabilities":{"yes":0.92,"no":0.08}}}}`))
	}))
	defer srv.Close()

	c := OpenRouterDecision{systemOneClient: systemOneClient{
		APIKey: "sk-or-1",
		URL:    srv.URL,
	}}
	ans, err := c.Choice(context.Background(), "state text", "pick one", testCriteria)
	if err != nil {
		t.Fatal(err)
	}
	if ans.Choice != "yes" || ans.Confidence != 0.92 {
		t.Fatalf("ans = %+v", ans)
	}
	if got["model"] != OpenRouterJevModel {
		t.Fatalf("model = %v, want %q", got["model"], OpenRouterJevModel)
	}
	if _, err := (OpenRouterDecision{}).Choice(context.Background(), "s", "q", testCriteria); err == nil || !strings.Contains(err.Error(), "openrouter") {
		t.Fatalf("missing key err = %v, want openrouter error", err)
	}
}
