package evaluation

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/selfship-ai/selfship/pkg/skills"
)

func TestSaveLabelsKeepsOtherSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yml")
	if err := os.WriteFile(path, []byte("version: 1\nevaluation:\n  mode: tool\n  tool: hermes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SaveLabels(path, LabelSettings{Classifier: ClassifierLLM}); err != nil {
		t.Fatal(err)
	}
	got, err := LoadLabels(path)
	if err != nil || got.Classifier != ClassifierLLM {
		t.Fatalf("labels = %+v err = %v", got, err)
	}
	ev, err := LoadFile(path)
	if err != nil || ev.Tool != "hermes" {
		t.Fatalf("evaluation lost: %+v err = %v", ev, err)
	}
}

func TestCurrentLabelsPrefersEnvironment(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv(skills.DirectionClassifierEnv, "")
	t.Setenv(skills.TypesafeKeyEnv, "")
	path := ConfigPath()
	if err := SaveLabels(path, LabelSettings{Classifier: ClassifierLLM}); err != nil {
		t.Fatal(err)
	}
	if c, _ := CurrentLabels(path); c.Jev() || c.Classifier != ClassifierLLM || c.KeySaved {
		t.Fatalf("no key: %+v", c)
	}
	if err := WriteTypesafeKey("file-key"); err != nil {
		t.Fatal(err)
	}
	if c, _ := CurrentLabels(path); !c.Jev() || !c.KeySaved || c.key != "file-key" {
		t.Fatalf("saved key: %+v", c)
	}
	t.Setenv(skills.TypesafeKeyEnv, "env-key")
	if c, _ := CurrentLabels(path); c.key != "env-key" || !c.KeyFromEnv {
		t.Fatalf("env key: %+v", c)
	}
	t.Setenv(skills.DirectionClassifierEnv, "words")
	if c, _ := CurrentLabels(path); c.Jev() || !c.FromEnv {
		t.Fatalf("env words: %+v", c)
	}
	if StepLabeller() != nil {
		t.Fatal("env words still gave a labeller")
	}
	t.Setenv(skills.DirectionClassifierEnv, "LLM")
	if err := SaveLabels(path, LabelSettings{Classifier: ClassifierWords}); err != nil {
		t.Fatal(err)
	}
	if l, ok := StepLabeller().(skills.JevLabeller); !ok || l.Client.APIKey != "env-key" {
		t.Fatalf("env llm: %#v", StepLabeller())
	}
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), "key") {
		t.Fatalf("a key landed in config.yml: %s", b)
	}
}
