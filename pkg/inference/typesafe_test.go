package inference

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

var testCriteria = map[string]string{"yes": "agrees", "no": "disagrees"}

func TestJevChoiceSendsQuestionAndReadsAnswer(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k1" {
			t.Errorf("auth = %q", r.Header.Get("Authorization"))
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(`{"model":"jev-1.14.0","answers":{"label":{"type":"choice","choice":"no","confidence":0.8,"probabilities":{"yes":0.1,"no":0.9}}},"usage":{"input_tokens":12,"output_tokens":1}}`))
	}))
	defer srv.Close()

	ans, err := Jev{APIKey: "k1", URL: srv.URL}.Choice(context.Background(), "hello", "agree?", testCriteria)
	if err != nil {
		t.Fatal(err)
	}
	if ans.Choice != "no" || ans.Confidence != 0.8 || ans.Probabilities["no"] != 0.9 {
		t.Fatalf("ans = %+v", ans)
	}
	q := got["questions"].(map[string]any)["label"].(map[string]any)
	if got["model"] != JevModel || got["state"] != "hello" || q["type"] != "choice" || q["instructions"] != "agree?" ||
		q["criteria"].(map[string]any)["yes"] != "agrees" {
		t.Fatalf("request = %v", got)
	}
}

func TestJevChoiceRetriesWhenBusy(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(529)
			return
		}
		w.Write([]byte(`{"answers":{"label":{"type":"choice","choice":"yes"}}}`))
	}))
	defer srv.Close()
	ans, err := Jev{APIKey: "k", URL: srv.URL}.Choice(context.Background(), "s", "q", testCriteria)
	if err != nil || ans.Choice != "yes" || calls != 2 {
		t.Fatalf("ans = %+v err = %v calls = %d", ans, err, calls)
	}
}

func TestJevChoiceErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
		want   string
	}{
		"unauthorized":   {401, `{"detail":"bad key"}`, "status 401"},
		"unknown choice": {200, `{"answers":{"label":{"type":"choice","choice":"maybe"}}}`, "unknown choice"},
		"no answer":      {200, `{"answers":{}}`, "no choice answer"},
		"not json":       {200, `nope`, "decode"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			_, err := Jev{APIKey: "k", URL: srv.URL}.Choice(context.Background(), "s", "q", testCriteria)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
	if _, err := (Jev{}).Choice(context.Background(), "s", "q", testCriteria); err == nil {
		t.Fatal("no key: want error")
	}
}
