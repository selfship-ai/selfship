package evaluation

import "testing"

func TestClientPicksUpSavedRuntime(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	c := NewClient()
	if c.Available() {
		t.Fatal("client is available before a runtime is saved")
	}

	keyPath, err := WriteAPIKey("sk-test-client")
	if err != nil {
		t.Fatal(err)
	}
	if err := Save(Settings{
		Mode:   ModeOpenAI,
		OpenAI: OpenAIConfig{BaseURL: "https://example.test/v1", Model: "demo", APIKeyFile: keyPath},
	}); err != nil {
		t.Fatal(err)
	}
	if !c.Available() || c.Model() != "demo" {
		t.Fatalf("client after save: available=%v model=%q", c.Available(), c.Model())
	}
}
