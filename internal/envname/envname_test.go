package envname

import "testing"

func TestGetPrefersSelfshipName(t *testing.T) {
	t.Setenv("SELFSHIP_TOKEN", "new")
	t.Setenv("APTSY_TOKEN", "old")
	if got := Get("TOKEN"); got != "new" {
		t.Fatalf("Get = %q, want new", got)
	}
}

func TestGetFallsBackToAptsyName(t *testing.T) {
	t.Setenv("SELFSHIP_TOKEN", "")
	t.Setenv("APTSY_TOKEN", "old")
	if got := Get("TOKEN"); got != "old" {
		t.Fatalf("Get = %q, want old", got)
	}
}

func TestOrUsesFallback(t *testing.T) {
	t.Setenv("SELFSHIP_API_URL", "")
	t.Setenv("APTSY_API_URL", "")
	if got := Or("API_URL", "https://example.test"); got != "https://example.test" {
		t.Fatalf("Or = %q", got)
	}
}
