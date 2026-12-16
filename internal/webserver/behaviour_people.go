package webserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/selfship-ai/selfship/internal/config"
	"github.com/selfship-ai/selfship/internal/evaluation"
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

// setPerson fills the page's person fields and picker from the last pass.
// Links and forms leave the person out when it is the default, so plain
// Behaviour URLs keep showing the default person.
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
	people, err := s.store.ListBehaviourPeople()
	if err != nil {
		return
	}
	found := page.Person == ""
	for _, p := range people {
		sel := p.Person == page.Person
		found = found || sel
		page.People = append(page.People, personOption{
			Value:    p.Person,
			Label:    fmt.Sprintf("%s · %d decisions", p.Name, p.Turns),
			Selected: sel,
		})
		if sel {
			page.PersonName = p.Name
		}
	}
	if !found {
		// A person the last pass has no summary for (a new entry in
		// config.yml, or an old link). Keep them selectable.
		name := strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(page.Person, "person:"), "email:"), "account:")
		page.PersonName = name
		page.People = append(page.People, personOption{Value: page.Person, Label: name + " · not analysed yet", Selected: true})
	}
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
