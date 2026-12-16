package people

import (
	"strings"
	"testing"
)

func TestResolveGroupsIdentitiesIntoOnePerson(t *testing.T) {
	d, err := New([]Person{
		{Name: "Ana", Emails: []string{"ana@work.example", "Ana@Side.example"}, AccountIDs: []string{"user_ana"}, Unknown: true},
		{Name: "Bo", Emails: []string{"bo@work.example"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ana := Match{Key: "person:Ana", Name: "Ana", Listed: true}
	cases := []struct {
		name string
		id   Identity
		want Match
	}{
		{"first email", Identity{Email: "ana@work.example"}, ana},
		{"second email, other case", Identity{Email: " ANA@side.example "}, ana},
		{"account id only", Identity{HumanID: "user_ana"}, ana},
		{"account uuid only", Identity{AccountUUID: "user_ana"}, ana},
		{"email in human_id", Identity{HumanID: "ana@side.example"}, ana},
		{"no identity goes to unknown owner", Identity{}, ana},
		{"other listed person", Identity{Email: "bo@work.example", HumanID: "user_bo"}, Match{Key: "person:Bo", Name: "Bo", Listed: true}},
		{"unlisted email", Identity{Email: "cy@work.example", HumanID: "user_cy"}, Match{Key: "email:cy@work.example", Name: "cy@work.example"}},
		{"unlisted account", Identity{HumanID: "user_cy"}, Match{Key: "account:user_cy", Name: "user_cy"}},
		{"email wins over account", Identity{Email: "bo@work.example", HumanID: "user_ana"}, Match{Key: "person:Bo", Name: "Bo", Listed: true}},
	}
	for _, c := range cases {
		if got := d.Resolve(c.id); got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestResolveWithoutUnknownOwner(t *testing.T) {
	d, err := New([]Person{{Name: "Ana", Emails: []string{"ana@work.example"}}})
	if err != nil {
		t.Fatal(err)
	}
	if got := d.Resolve(Identity{}); got != (Match{}) {
		t.Fatalf("no identity: got %+v, want empty", got)
	}
	if got := (&Directory{}).Resolve(Identity{}); got != (Match{}) {
		t.Fatalf("zero directory: got %+v, want empty", got)
	}
	var nilDir *Directory
	if got := nilDir.Resolve(Identity{Email: "x@y.example"}); got.Key != "email:x@y.example" {
		t.Fatalf("nil directory: got %+v", got)
	}
}

func TestNewRejectsConflicts(t *testing.T) {
	cases := []struct {
		list []Person
		want string
	}{
		{[]Person{{Name: " "}}, "no name"},
		{[]Person{{Name: "Ana"}, {Name: "ana"}}, "listed twice"},
		{[]Person{{Name: "Ana", Emails: []string{"a@x.example"}}, {Name: "Bo", Emails: []string{"A@x.example"}}}, "email a@x.example"},
		{[]Person{{Name: "Ana", AccountIDs: []string{"u1"}}, {Name: "Bo", AccountIDs: []string{"u1"}}}, "account id u1"},
		{[]Person{{Name: "Ana", Unknown: true}, {Name: "Bo", Unknown: true}}, "unknown sessions"},
	}
	for _, c := range cases {
		_, err := New(c.list)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: got %v, want error containing %q", c.list, err, c.want)
		}
	}
}
