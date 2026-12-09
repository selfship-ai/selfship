package inference_test

import (
	"testing"

	"github.com/selfship-ai/selfship/pkg/inference"
)

func TestRedactAndCosine(t *testing.T) {
	s := inference.RedactSecrets("token: sk-abcdefghijklmnopqrstuvwxyz123456")
	if s == "" || contains(s, "sk-abc") {
		t.Fatalf("redact failed: %q", s)
	}
	for _, secret := range []string{"apk_abcdefghijklmnopqrstuvwxyz0123", "AKIAIOSFODNN7EXAMPLE"} {
		if out := inference.RedactSecrets("value " + secret + " end"); contains(out, secret) {
			t.Fatalf("redact failed for %s: %q", secret, out)
		}
	}
	a := inference.LexicalEmbedding("scheduled job idempotency", 32)
	b := inference.LexicalEmbedding("scheduled job idempotency overlap", 32)
	c := inference.LexicalEmbedding("totally unrelated topic", 32)
	if inference.CosineSimilarity(a, b) <= inference.CosineSimilarity(a, c) {
		t.Fatal("expected related texts to be closer")
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 ||
		(func() bool {
			for i := 0; i+len(sub) <= len(s); i++ {
				if s[i:i+len(sub)] == sub {
					return true
				}
			}
			return false
		})())
}
