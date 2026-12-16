package storage

import "testing"

func TestBehaviourPeopleRoundTrip(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.ReplaceBehaviourPeople([]BehaviourPerson{
		{Person: "email:bo@x.example", Name: "bo@x.example", Sessions: 2, Turns: 5, SummaryJSON: `{"b":1}`},
		{Person: "person:Ana", Name: "Ana", Listed: true, Sessions: 4, Turns: 9, SummaryJSON: `{"a":1}`},
	}); err != nil {
		t.Fatal(err)
	}
	list, err := store.ListBehaviourPeople()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Person != "person:Ana" || !list[0].Listed || list[0].SummaryJSON != "" {
		t.Fatalf("list = %+v (want Ana first, summary left out)", list)
	}
	ana, err := store.GetBehaviourPerson("person:Ana")
	if err != nil || ana == nil || ana.SummaryJSON != `{"a":1}` || ana.Turns != 9 {
		t.Fatalf("get Ana = %+v, %v", ana, err)
	}
	if missing, err := store.GetBehaviourPerson("person:Cy"); err != nil || missing != nil {
		t.Fatalf("missing person = %+v, %v", missing, err)
	}

	// A new pass replaces every person.
	if err := store.ReplaceBehaviourPeople([]BehaviourPerson{{Person: "person:Ana", Name: "Ana", Listed: true}}); err != nil {
		t.Fatal(err)
	}
	if list, _ := store.ListBehaviourPeople(); len(list) != 1 {
		t.Fatalf("after replace: %+v", list)
	}
}

func TestBehaviourTurnPersonAndSessionIdentity(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.ReplaceBehaviourTurns([]BehaviourTurn{{Tool: "cursor", SessionID: "s1", Idx: 1, Person: "person:Ana"}}); err != nil {
		t.Fatal(err)
	}
	turns, err := store.ListBehaviourTurns()
	if err != nil || len(turns) != 1 || turns[0].Person != "person:Ana" {
		t.Fatalf("turns = %+v, %v", turns, err)
	}

	if _, err := store.UpsertSession(Session{Tool: "cursor", SessionID: "s1", HumanID: "user_ana"}); err != nil {
		t.Fatal(err)
	}
	ids, err := store.SessionIdentities()
	if err != nil || ids["cursor\x00s1"].HumanID != "user_ana" {
		t.Fatalf("identities = %+v, %v", ids, err)
	}
	if id, err := store.SessionIdentityOf("cursor", "s1"); err != nil || id.HumanID != "user_ana" {
		t.Fatalf("identity = %+v, %v", id, err)
	}
	if id, err := store.SessionIdentityOf("cursor", "nope"); err != nil || id != (SessionIdentity{}) {
		t.Fatalf("missing session identity = %+v, %v", id, err)
	}
}
