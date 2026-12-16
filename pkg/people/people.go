// Package people groups the identities a session can carry (emails and
// account ids) into named people, so per-person analysis can treat one
// person's work accounts as one individual.
//
// The local daemon reads the list from the people: section of config.yml.
// A session whose identity no listed person claims is its own person, keyed
// by its email or account id.
package people

import (
	"fmt"
	"strings"
)

// Person is one entry under people: in config.yml.
type Person struct {
	Name string `yaml:"name"`
	// Emails are matched without regard to case.
	Emails []string `yaml:"emails,omitempty"`
	// AccountIDs are matched exactly against a session's human_id or account
	// uuid.
	AccountIDs []string `yaml:"account_ids,omitempty"`
	// Unknown claims every session that has no email and no account id.
	// At most one person may set it.
	Unknown bool `yaml:"unknown,omitempty"`
}

// Identity is what a session knows about who ran it.
type Identity struct {
	Email       string
	HumanID     string
	AccountUUID string
}

// Match is the person a session belongs to.
type Match struct {
	// Key is stable for one person: "person:<name>" for a listed person,
	// "email:<email>" or "account:<id>" for an unlisted identity, and empty
	// when the session has no identity and no person claims unknown sessions.
	Key string
	// Name is what to show: the listed name, or the email or account id.
	Name string
	// Listed reports whether a people: entry claimed the session.
	Listed bool
}

// Directory resolves sessions to people. The zero value lists nobody.
type Directory struct {
	people    []Person
	byEmail   map[string]int
	byAccount map[string]int
	// unknown is the index plus one of the person who claims unknown
	// sessions, so the zero value claims none.
	unknown int
}

// New checks list and builds a Directory from it. A name must be set and
// unique, and an email or account id may belong to one person only.
func New(list []Person) (*Directory, error) {
	d := &Directory{byEmail: map[string]int{}, byAccount: map[string]int{}}
	names := map[string]bool{}
	for i, p := range list {
		p.Name = strings.TrimSpace(p.Name)
		if p.Name == "" {
			return nil, fmt.Errorf("people: entry %d has no name", i+1)
		}
		if names[strings.ToLower(p.Name)] {
			return nil, fmt.Errorf("people: %q is listed twice", p.Name)
		}
		names[strings.ToLower(p.Name)] = true
		for _, e := range p.Emails {
			k := normEmail(e)
			if k == "" {
				continue
			}
			if j, ok := d.byEmail[k]; ok {
				return nil, fmt.Errorf("people: email %s belongs to both %q and %q", k, d.people[j].Name, p.Name)
			}
			d.byEmail[k] = len(d.people)
		}
		for _, a := range p.AccountIDs {
			k := strings.TrimSpace(a)
			if k == "" {
				continue
			}
			if j, ok := d.byAccount[k]; ok {
				return nil, fmt.Errorf("people: account id %s belongs to both %q and %q", k, d.people[j].Name, p.Name)
			}
			d.byAccount[k] = len(d.people)
		}
		if p.Unknown {
			if d.unknown > 0 {
				return nil, fmt.Errorf("people: both %q and %q claim unknown sessions", d.people[d.unknown-1].Name, p.Name)
			}
			d.unknown = len(d.people) + 1
		}
		d.people = append(d.people, p)
	}
	return d, nil
}

// People returns the listed people in file order.
func (d *Directory) People() []Person {
	if d == nil {
		return nil
	}
	return append([]Person(nil), d.people...)
}

// Resolve finds the person a session belongs to. The email is tried first,
// then the account ids. A human_id that is an email is matched as one.
func (d *Directory) Resolve(id Identity) Match {
	email := normEmail(id.Email)
	humanID := strings.TrimSpace(id.HumanID)
	uuid := strings.TrimSpace(id.AccountUUID)
	if email == "" && strings.Contains(humanID, "@") {
		email = normEmail(humanID)
		humanID = ""
	}
	if d != nil {
		if i, ok := d.byEmail[email]; ok && email != "" {
			return d.listed(i)
		}
		for _, a := range []string{humanID, uuid} {
			if i, ok := d.byAccount[a]; ok && a != "" {
				return d.listed(i)
			}
		}
	}
	switch {
	case email != "":
		return Match{Key: "email:" + email, Name: email}
	case humanID != "":
		return Match{Key: "account:" + humanID, Name: humanID}
	case uuid != "":
		return Match{Key: "account:" + uuid, Name: uuid}
	}
	if d != nil && d.unknown > 0 {
		return d.listed(d.unknown - 1)
	}
	return Match{}
}

func (d *Directory) listed(i int) Match {
	name := d.people[i].Name
	return Match{Key: "person:" + name, Name: name, Listed: true}
}

func normEmail(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}
