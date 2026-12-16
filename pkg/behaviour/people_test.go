package behaviour

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/selfship-ai/selfship/pkg/people"
	"github.com/selfship-ai/selfship/pkg/storage"
)

func usePeople(t *testing.T, list []people.Person) {
	t.Helper()
	dir, err := people.New(list)
	if err != nil {
		t.Fatal(err)
	}
	SetPeople(func() (*people.Directory, error) { return dir, nil })
	t.Cleanup(func() { SetPeople(nil) })
}

func seedDialogue(t *testing.T, store *storage.Store, sid, humanID string) {
	t.Helper()
	rowID, err := store.UpsertSession(storage.Session{
		Tool: "cursor", SessionID: sid, Workspace: "/repo", HumanID: humanID, LastUpdatedAt: "2026-10-01T00:00:00Z",
	})
	if err != nil {
		t.Fatal(err)
	}
	msgs := []storage.Message{
		{SessionRowID: rowID, Tool: "cursor", SessionID: sid, Source: "t", SourceMessageID: "1", Seq: 1, Kind: "user_text", Role: "user", Text: "implement feature " + sid},
		{SessionRowID: rowID, Tool: "cursor", SessionID: sid, Source: "t", SourceMessageID: "2", Seq: 2, Kind: "assistant_text", Role: "assistant", Text: "Implemented."},
		{SessionRowID: rowID, Tool: "cursor", SessionID: sid, Source: "t", SourceMessageID: "3", Seq: 3, Kind: "user_text", Role: "user", Text: "run tests before shipping " + sid},
		{SessionRowID: rowID, Tool: "cursor", SessionID: sid, Source: "t", SourceMessageID: "4", Seq: 4, Kind: "assistant_text", Role: "assistant", Text: "All tests pass."},
	}
	if _, err := store.CommitExtraction(rowID, msgs, storage.Watermark{Tool: "cursor", SessionID: sid}); err != nil {
		t.Fatal(err)
	}
}

func TestAnalysePeopleBuildsOneSummaryPerPerson(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	usePeople(t, []people.Person{
		{Name: "Ana", Emails: []string{"ana@work.example", "ana@side.example"}, Unknown: true},
		{Name: "Bo", AccountIDs: []string{"user_bo"}},
	})
	seedDialogue(t, store, "a1", "ana@work.example")
	seedDialogue(t, store, "a2", "ana@side.example")
	seedDialogue(t, store, "a3", "") // no identity: Ana claims unknown sessions
	seedDialogue(t, store, "b1", "user_bo")
	seedDialogue(t, store, "c1", "cy@other.example")

	res, _, err := AnalysePeople(context.Background(), store, &stubChoiceClient{}, "p", "m")
	if err != nil {
		t.Fatal(err)
	}
	if res.All.Sessions != 5 {
		t.Fatalf("all sessions = %d, want 5", res.All.Sessions)
	}
	got := map[string]int{}
	for _, p := range res.People {
		got[p.Person.Key] = p.Summary.Sessions
	}
	want := map[string]int{"person:Ana": 3, "person:Bo": 1, "email:cy@other.example": 1}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("people = %v, want %v", got, want)
	}
	if res.People[0].Person.Key != "person:Ana" || !res.People[0].Person.Listed {
		t.Fatalf("first person = %+v, want listed Ana (most turns)", res.People[0].Person)
	}

	turns, err := store.ListBehaviourTurns()
	if err != nil {
		t.Fatal(err)
	}
	for _, tr := range turns {
		wantPerson := map[string]string{"a1": "person:Ana", "a2": "person:Ana", "a3": "person:Ana", "b1": "person:Bo", "c1": "email:cy@other.example"}[tr.SessionID]
		if tr.Person != wantPerson {
			t.Fatalf("turn %s/%d person = %q, want %q", tr.SessionID, tr.Idx, tr.Person, wantPerson)
		}
	}
}

func TestAnalysePeopleWithoutListKeepsIdentitiesApart(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	SetPeople(func() (*people.Directory, error) { return nil, errors.New("bad yaml") })
	t.Cleanup(func() { SetPeople(nil) })
	seedDialogue(t, store, "a1", "ana@work.example")
	seedDialogue(t, store, "x1", "")

	res, _, err := AnalysePeople(context.Background(), store, &stubChoiceClient{}, "p", "m")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, p := range res.People {
		got[p.Person.Key] = true
	}
	if !got["email:ana@work.example"] || !got[UnknownPerson] || len(got) != 2 {
		t.Fatalf("people = %v", got)
	}
}

func TestModelTurnsFallsBackBelowMinimum(t *testing.T) {
	var all []storage.BehaviourTurn
	for i := 0; i < MinPersonTurns; i++ {
		all = append(all, storage.BehaviourTurn{SessionID: fmt.Sprint("a", i), Person: "person:Ana"})
	}
	for i := 0; i < 5; i++ {
		all = append(all, storage.BehaviourTurn{SessionID: fmt.Sprint("b", i), Person: "person:Bo"})
	}
	if got, personal := ModelTurns(all, "person:Ana"); !personal || len(got) != MinPersonTurns {
		t.Fatalf("Ana: personal=%v len=%d", personal, len(got))
	}
	if got, personal := ModelTurns(all, "person:Bo"); personal || len(got) != len(all) {
		t.Fatalf("Bo: personal=%v len=%d, want everyone's", personal, len(got))
	}
	if got, personal := ModelTurns(all, ""); personal || len(got) != len(all) {
		t.Fatalf("everyone: personal=%v len=%d", personal, len(got))
	}
	if got := TurnsFor(all, "person:Bo"); len(got) != 5 {
		t.Fatalf("TurnsFor Bo = %d", len(got))
	}
}

func TestAutoAlignRecordsSessionPerson(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	SetClient(nil)
	usePeople(t, []people.Person{{Name: "Bo", AccountIDs: []string{"user_bo"}}})
	cycleT := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	cycle := seedAutoAlignModel(t, store, cycleT)

	at := cycleT.Add(10 * time.Minute).Format(time.RFC3339)
	rowID, err := store.UpsertSession(storage.Session{Tool: "cursor", SessionID: "live-bo", HumanID: "user_bo", LastUpdatedAt: at})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitExtraction(rowID, []storage.Message{
		{SessionRowID: rowID, Tool: "cursor", SessionID: "live-bo", Source: "t", SourceMessageID: "1", Seq: 1, Role: "user", Kind: storage.KindUserText, Text: "Build feature", CreatedAt: at},
		{SessionRowID: rowID, Tool: "cursor", SessionID: "live-bo", Source: "t", SourceMessageID: "2", Seq: 2, Role: "assistant", Kind: storage.KindAssistantText, Text: "Done.", CreatedAt: at},
	}, storage.Watermark{Tool: "cursor", SessionID: "live-bo"}); err != nil {
		t.Fatal(err)
	}
	res, err := AutoAlignSession(context.Background(), store, "cursor", "live-bo")
	if err != nil {
		t.Fatal(err)
	}
	if res.TurnsPending != 1 {
		t.Fatalf("pending = %+v", res)
	}
	rec, err := store.GetAutoAlignTurn(cycle.ID, "cursor", "live-bo", 1)
	if err != nil || rec == nil {
		t.Fatalf("pending turn missing: %v", err)
	}
	if rec.Person != "person:Bo" {
		t.Fatalf("person = %q, want person:Bo", rec.Person)
	}
	if st, _ := store.GetAutoAlignStatsFor(cycle.ID, "person:Bo"); st.PendingTurns != 1 {
		t.Fatalf("Bo stats = %+v", st)
	}
	if st, _ := store.GetAutoAlignStatsFor(cycle.ID, "person:Ana"); st.PendingTurns != 0 || st.TotalSessions != 0 {
		t.Fatalf("Ana stats = %+v", st)
	}
	if rows, _ := store.ListAutoAlignSessionsFor(cycle.ID, "person:Ana", 10); len(rows) != 0 {
		t.Fatalf("Ana sessions = %d", len(rows))
	}
	if rows, _ := store.ListAutoAlignSessions(cycle.ID, 10); len(rows) != 1 {
		t.Fatalf("all sessions = %d", len(rows))
	}
}

func TestFillAutoAlignPeopleCoversEarlierRows(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.UpsertSession(storage.Session{Tool: "cursor", SessionID: "old", HumanID: "user_bo"}); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishBehaviourRun(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), 0, "ok", "", 0, 0, "{}"); err != nil {
		t.Fatal(err)
	}
	cycle, _ := store.ActiveAutoAlignCycle()
	for i, person := range []string{"", "person:Kept"} {
		if err := store.UpsertAutoAlignPending(storage.AutoAlignTurn{CycleID: cycle.ID, Tool: "cursor", SessionID: "old", TurnIdx: i + 1, Person: person}); err != nil {
			t.Fatal(err)
		}
	}
	dir, err := people.New([]people.Person{{Name: "Bo", AccountIDs: []string{"user_bo"}}})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := fillAutoAlignPeople(store, dir); err != nil || n != 1 {
		t.Fatalf("filled %d, %v", n, err)
	}
	for idx, want := range map[int]string{1: "person:Bo", 2: "person:Kept"} {
		rec, _ := store.GetAutoAlignTurn(cycle.ID, "cursor", "old", idx)
		if rec == nil || rec.Person != want {
			t.Fatalf("turn %d person = %+v, want %s", idx, rec, want)
		}
	}
	if n, _ := fillAutoAlignPeople(store, dir); n != 0 {
		t.Fatalf("second fill touched %d sessions", n)
	}
}

func TestPeopleWithSessionsCountsEveryone(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, s := range []storage.Session{
		{Tool: "cursor", SessionID: "a1"},
		{Tool: "claude_code", SessionID: "a2", HumanID: "ana@work.example"},
		{Tool: "claude_code", SessionID: "a3", HumanID: "user_ana"},
		{Tool: "claude_code", SessionID: "b1", HumanID: "bo@work.example"},
	} {
		if _, err := store.UpsertSession(s); err != nil {
			t.Fatal(err)
		}
	}
	dir, err := people.New([]people.Person{{Name: "Ana", Emails: []string{"ana@work.example"}, AccountIDs: []string{"user_ana"}, Unknown: true}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := PeopleWithSessions(store, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Key != "person:Ana" || got[0].Sessions != 3 || got[1].Key != "email:bo@work.example" || got[1].Sessions != 1 {
		t.Fatalf("got %+v", got)
	}
	got, _ = PeopleWithSessions(store, nil)
	keys := map[string]int{}
	for _, p := range got {
		keys[p.Key] = p.Sessions
	}
	if keys[UnknownPerson] != 1 || keys["email:ana@work.example"] != 1 || keys["account:user_ana"] != 1 {
		t.Fatalf("without a list: %+v", got)
	}
}
