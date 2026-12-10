package skills

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/selfship-ai/selfship/pkg/inference"
	"github.com/selfship-ai/selfship/pkg/storage"
)

func TestCitedDropsThinAndUnknownSessions(t *testing.T) {
	valid := map[string]bool{"cursor a": true, "cursor b": true, "codex c": true}
	got := Cited([]Proposal{
		{Key: "ok", Sessions: []string{"cursor a", "## cursor b", " codex  c ", "cursor a"}},
		{Key: "thin", Sessions: []string{"cursor a", "cursor b"}},
		{Key: "made-up", Sessions: []string{"cursor a", "cursor b", "cursor zzz"}},
		{Key: "none"},
	}, valid, 3)
	if len(got) != 1 || got[0].Key != "ok" {
		t.Fatalf("cited = %#v", got)
	}
	if strings.Join(got[0].Sessions, ",") != "cursor a,cursor b,codex c" {
		t.Fatalf("sessions = %#v", got[0].Sessions)
	}
}

func TestMergeCapsNewProposals(t *testing.T) {
	existing := []Proposal{{Key: "open-one", Title: "Old", Body: "b", Status: StatusProposed}}
	var incoming []Proposal
	for i := 0; i < maxNewPerPass+3; i++ {
		incoming = append(incoming, Proposal{Key: fmt.Sprintf("new-%d", i), Title: "t", Body: "b"})
	}
	incoming = append(incoming, Proposal{Key: "open-one", Title: "Fresh", Body: "b"})
	got := Merge(existing, incoming)
	created, updated := countUpserts(existing, got)
	if created != maxNewPerPass || updated != 1 {
		t.Fatalf("created=%d updated=%d", created, updated)
	}
}

func TestParseReadsSessionsAndFence(t *testing.T) {
	got, err := Parse("```json\n{\"skills\":[{\"key\":\"k\",\"title\":\"T\",\"body\":\"B\\n## Verification\\nCheck it.\",\"sessions\":[\"cursor a\"]}]}\n```")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len(got[0].Sessions) != 1 || got[0].Sessions[0] != "cursor a" {
		t.Fatalf("parsed = %#v", got)
	}
}

// Each batch may name a job seen once. The threshold applies after the reduce
// step, and the reduce step cannot cite sessions no batch cited.
func TestDiscoverAppliesThresholdAfterReduce(t *testing.T) {
	var dialogues []Dialogue
	long := strings.Repeat("w", maxTurnRunes)
	for i := 0; i < 60; i++ {
		turns := make([]Turn, 8)
		for j := range turns {
			turns[j] = Turn{Role: "user", Text: long}
		}
		dialogues = append(dialogues, Dialogue{Tool: "cursor", SessionID: fmt.Sprintf("s%02d", i), Turns: turns})
	}
	if n := len(Batches(dialogues)); n < 3 {
		t.Fatalf("batches = %d, want at least 3", n)
	}
	calls := 0
	var cited []string
	model := &inference.Stub{ChatFn: func(_ context.Context, req inference.ChatRequest) (inference.ChatResponse, error) {
		calls++
		if strings.HasPrefix(req.User, "Merge these candidate skills") {
			if !strings.Contains(req.User, "sessions: cursor s00") {
				t.Fatalf("reduce prompt lacks sessions: %s", req.User)
			}
			return inference.ChatResponse{Content: fmt.Sprintf(`{"skills":[
				{"key":"rotate-secret","title":"Rotate a prod secret","body":"steps\n## Verification\nCheck it.","evidence":"e","sessions":[%q,%q,%q]},
				{"key":"invented","title":"Invented","body":"steps\n## Verification\nCheck it.","evidence":"e","sessions":["cursor s00","cursor s01","cursor s02"]}
			]}`, cited[0], cited[1], cited[2])}, nil
		}
		// One candidate per batch, cited from the first session in it.
		first := ""
		for _, line := range strings.Split(req.User, "\n") {
			if strings.HasPrefix(line, "## cursor ") {
				first = strings.TrimPrefix(line, "## ")
				break
			}
		}
		cited = append(cited, first)
		return inference.ChatResponse{Content: fmt.Sprintf(`{"skills":[{"key":"rotate-secret","title":"Rotate a prod secret","body":"steps\n## Verification\nCheck it.","evidence":"once","sessions":[%q]}]}`, first)}, nil
	}}
	found, err := Discover(context.Background(), model, Input{Dialogues: dialogues})
	if err != nil {
		t.Fatal(err)
	}
	if calls < 4 {
		t.Fatalf("calls = %d", calls)
	}
	// Each batch saw the job once; merged, it clears the bar. "invented"
	// cites s01 and s02, which no batch cited, so it is dropped.
	if len(found.Upserts) != 1 || found.Upserts[0].Key != "rotate-secret" || len(found.Upserts[0].Sessions) != 3 {
		t.Fatalf("upserts = %#v", found.Upserts)
	}
}

func TestPassReviewsOpenProposalsOnce(t *testing.T) {
	store := openStore(t)
	if err := store.UpsertProposedSkills([]storage.SkillProposal{
		{Key: "noise", Title: "Plan then build", Body: "b", Status: StatusProposed},
		{Key: "good", Title: "Weekly IPO verdicts", Body: "b", Status: StatusProposed},
		{Key: "mine", Title: "Mine", Body: "b", Status: StatusProposed},
		{Key: "kept", Title: "Kept", Body: "b", Status: StatusProposed},
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateSkillProposal(storage.SkillProposal{Key: "mine", Title: "Mine", Body: "edited", Status: StatusProposed, Edited: true}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateSkillProposal(storage.SkillProposal{Key: "kept", Title: "Kept", Body: "b", Status: StatusAccepted}); err != nil {
		t.Fatal(err)
	}
	if err := store.RequestSkillDiscovery(); err != nil {
		t.Fatal(err)
	}
	judgeCalls := 0
	model := &inference.Stub{ChatFn: func(_ context.Context, req inference.ChatRequest) (inference.ChatResponse, error) {
		if strings.Contains(req.System, "You review skills") {
			judgeCalls++
			if strings.Contains(req.User, "key mine") || strings.Contains(req.User, "key kept") {
				t.Fatalf("edited or decided skill sent for review: %s", req.User)
			}
			return inference.ChatResponse{Content: `{"verdicts":[
				{"key":"noise","keep":false,"reason":"working style"},
				{"key":"good","keep":true,"reason":"specific"},
				{"key":"mine","keep":false,"reason":"not judged"},
				{"key":"kept","keep":false,"reason":"not judged"}
			]}`}, nil
		}
		return inference.ChatResponse{Content: `{"skills":[]}`}, nil
	}}
	now := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	if err := Pass(context.Background(), store, model, now); err != nil {
		t.Fatal(err)
	}
	got, err := store.ListSkillProposals()
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]bool{}
	for _, p := range got {
		keys[p.Key] = true
	}
	if keys["noise"] || !keys["good"] || !keys["mine"] || !keys["kept"] {
		t.Fatalf("after review = %v", keys)
	}
	if err := store.RequestSkillDiscovery(); err != nil {
		t.Fatal(err)
	}
	if err := Pass(context.Background(), store, model, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if judgeCalls != 1 {
		t.Fatalf("judge calls = %d, want 1", judgeCalls)
	}
}

func TestInstalledReadsSkillFolders(t *testing.T) {
	home := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".claude/skills/double-check/SKILL.md", "---\nname: double-check\ndescription: >-\n  Double-checks work\n  before it ships.\n---\nbody\n")
	write(".hermes/skills/devops/deploy/SKILL.md", "---\nname: \"deploy\"\ndescription: Deploys the app.\n---\n")
	write(".cursor/skills/double-check/SKILL.md", "---\nname: double-check\ndescription: duplicate\n---\n")
	write(".claude/skills/.trash/old/SKILL.md", "---\nname: old\ndescription: trashed\n---\n")
	write(".codex/skills/nofront/SKILL.md", "no front matter\n")
	got := Installed(home)
	if len(got) != 2 {
		t.Fatalf("installed = %#v", got)
	}
	if got[0].Name != "deploy" || got[0].Description != "Deploys the app." {
		t.Fatalf("deploy = %#v", got[0])
	}
	if got[1].Name != "double-check" || got[1].Description != "Double-checks work before it ships." {
		t.Fatalf("double-check = %#v", got[1])
	}
}
