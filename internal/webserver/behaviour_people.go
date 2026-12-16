package webserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/selfship-ai/selfship/internal/config"
	"github.com/selfship-ai/selfship/internal/evaluation"
	"github.com/selfship-ai/selfship/pkg/behaviour"
)

// allPeople is the person query value that shows everyone together.
const allPeople = "all"

// personOption is one entry in the Behaviour pages' person picker.
type personOption struct {
	Value    string
	Label    string
	Selected bool
}

// personKey turns a person query value into a pkg/people key; "" means everyone.
func personKey(q string) string {
	q = strings.TrimSpace(q)
	if q == allPeople {
		return ""
	}
	return q
}

// requestedPerson is the person query value of r. With no person in the
// request it is the person who claims unknown sessions in config.yml (the
// machine's owner), or everyone when no one does.
func requestedPerson(r *http.Request) string {
	if r != nil {
		if v := strings.TrimSpace(r.FormValue("person")); v != "" {
			return v
		}
	}
	return defaultPerson()
}

func defaultPerson() string {
	dir, err := config.LoadPeople(evaluation.ConfigPath())
	if err != nil {
		return allPeople
	}
	for _, p := range dir.People() {
		if p.Unknown {
			return "person:" + strings.TrimSpace(p.Name)
		}
	}
	return allPeople
}

// withPerson adds the person query value to path.
func withPerson(path, person string) string {
	if person == "" {
		return path
	}
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + "person=" + url.QueryEscape(person)
}

// setPerson fills the page's person fields and picker. The picker lists
// everyone the last pass stored a summary for, most decisions first, then
// everyone else who has sessions, so a person whose sessions have no
// decisions yet can still be picked. Links and forms leave the person out
// when it is the default, so plain Behaviour URLs keep showing the default.
func (s *Server) setPerson(page *behaviourPage, person string) {
	def := defaultPerson()
	if person == "" {
		person = def
	}
	page.Person = personKey(person)
	if person != def {
		page.PersonQuery = person
	}
	page.People = []personOption{{Value: allPeople, Label: "All people", Selected: page.Person == ""}}

	type entry struct {
		key, name string
		// sessions counts every stored session; analysed and decisions
		// are the last pass's multi-turn sessions and decision turns.
		sessions, analysed, decisions int
	}
	var order []*entry
	byKey := map[string]*entry{}
	add := func(key, name string) *entry {
		if e := byKey[key]; e != nil {
			return e
		}
		e := &entry{key: key, name: name}
		byKey[key] = e
		order = append(order, e)
		return e
	}
	if summaries, err := s.store.ListBehaviourPeople(); err == nil {
		for _, p := range summaries {
			e := add(p.Person, p.Name)
			e.analysed, e.decisions = p.Sessions, p.Turns
		}
	}
	dir, err := config.LoadPeople(evaluation.ConfigPath())
	if err != nil {
		dir = nil
	}
	if withSessions, err := behaviour.PeopleWithSessions(s.store, dir); err == nil {
		for _, p := range withSessions {
			add(p.Key, p.Name).sessions = p.Sessions
		}
	}
	if page.Person != "" && byKey[page.Person] == nil {
		// Someone with no sessions and no summary: a new entry in
		// config.yml, or an old link. Keep them selectable.
		add(page.Person, "")
	}
	// An unlisted email is shown by its local part in the narrow picker,
	// unless that would match another entry's label (another email with the
	// same local part, or a listed name); the page title keeps the address.
	seen := map[string]int{}
	for _, e := range order {
		if e.name == "" {
			e.name = strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(e.key, "person:"), "email:"), "account:")
		}
		if strings.HasPrefix(e.key, "email:") {
			seen[strings.ToLower(emailLocal(e.name))]++
		} else {
			seen[strings.ToLower(e.name)]++
		}
	}
	for _, e := range order {
		label := e.name
		if strings.HasPrefix(e.key, "email:") && seen[strings.ToLower(emailLocal(e.name))] == 1 {
			label = emailLocal(e.name)
		}
		sel := e.key == page.Person
		page.People = append(page.People, personOption{Value: e.key, Label: label, Selected: sel})
		if !sel {
			continue
		}
		page.PersonName, page.PersonSessions = e.name, e.sessions
		switch {
		case e.decisions > 0:
			page.PersonDetail = fmt.Sprintf("%s · %s", plural(e.analysed, "session"), plural(e.decisions, "decision"))
		case e.sessions > 0:
			page.PersonDetail = plural(e.sessions, "session") + " · no decisions yet"
		default:
			page.PersonDetail = "No sessions yet"
		}
	}
}

func emailLocal(email string) string {
	if i := strings.IndexByte(email, '@'); i > 0 {
		return email[:i]
	}
	return email
}

// personLead is the line under the page title.
func personLead(page behaviourPage) string {
	if page.Person == "" || page.PersonName == "" {
		return "How and why everyone here steers their coding agents across sessions."
	}
	return "How and why " + page.PersonName + " steers their coding agents across sessions."
}

// behaviourViewPath is the path of a Behaviour page view.
func behaviourViewPath(view string) string {
	switch view {
	case "verify":
		return "/behaviour/verify"
	case "autoalign":
		return "/behaviour/autoalign"
	}
	return "/behaviour"
}

// orDefaultPerson is person, or the default person when it is empty.
func orDefaultPerson(person string) string {
	if strings.TrimSpace(person) == "" {
		return defaultPerson()
	}
	return person
}

// replayVals is the hx-vals JSON for the next replay request. person comes
// from the request, so it is encoded as JSON rather than formatted.
func replayVals(index int, mode, person string) string {
	b, _ := json.Marshal(struct {
		Index  int    `json:"index"`
		Mode   string `json:"mode"`
		Person string `json:"person"`
	}{index, mode, person})
	return string(b)
}
