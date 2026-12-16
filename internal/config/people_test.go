package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/selfship-ai/selfship/pkg/people"
)

func TestLoadPeopleReadsSection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yml")
	body := `version: 1
people:
  - name: Ana
    emails: [ana@work.example, ana@side.example]
    account_ids: [user_ana]
    unknown: true
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := LoadPeople(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := d.Resolve(people.Identity{Email: "ana@side.example"}); got.Key != "person:Ana" {
		t.Fatalf("email: got %+v", got)
	}
	if got := d.Resolve(people.Identity{}); got.Key != "person:Ana" {
		t.Fatalf("unknown: got %+v", got)
	}
}

func TestLoadPeopleMissingFileListsNobody(t *testing.T) {
	d, err := LoadPeople(filepath.Join(t.TempDir(), "none.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(d.People()) != 0 {
		t.Fatalf("got %d people", len(d.People()))
	}
}

func TestLoadPeopleRejectsSharedEmail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yml")
	body := "people:\n  - name: Ana\n    emails: [a@x.example]\n  - name: Bo\n    emails: [a@x.example]\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPeople(path); err == nil || !strings.Contains(err.Error(), "belongs to both") {
		t.Fatalf("got %v", err)
	}
}

func TestSaveDocumentKeepsPeople(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yml")
	body := "version: 1\npeople:\n  - name: Ana\n    emails: [ana@work.example]\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := LoadDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveDocument(path, doc, nil); err != nil {
		t.Fatal(err)
	}
	d, err := LoadPeople(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := d.Resolve(people.Identity{Email: "ana@work.example"}); got.Key != "person:Ana" {
		t.Fatalf("after save: got %+v", got)
	}
}
