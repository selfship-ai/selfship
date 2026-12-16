package behaviour

import (
	"sync"

	"github.com/selfship-ai/selfship/pkg/people"
	"github.com/selfship-ai/selfship/pkg/storage"
)

// UnknownPerson is the person key of sessions that carry no identity when no
// listed person claims them.
const UnknownPerson = "unknown"

// MinPersonTurns is how many decision turns a person needs before predictions
// for their sessions are trained on their turns alone. Below it, predictions
// use everyone's turns.
const MinPersonTurns = 40

// PeopleSource returns the current people list. It is called at the start of
// every pass and every AutoAlign session, so an edit applies to the next one.
type PeopleSource func() (*people.Directory, error)

var (
	peopleMu  sync.RWMutex
	peopleSrc PeopleSource
)

// SetPeople sets where behaviour reads the people list. Without it every
// email or account id is its own person.
func SetPeople(f PeopleSource) {
	peopleMu.Lock()
	peopleSrc = f
	peopleMu.Unlock()
}

// currentPeople returns the people list, or nil (no one listed) with the
// error when it cannot be read.
func currentPeople() (*people.Directory, error) {
	peopleMu.RLock()
	f := peopleSrc
	peopleMu.RUnlock()
	if f == nil {
		return nil, nil
	}
	d, err := f()
	if err != nil {
		return nil, err
	}
	return d, nil
}

// Person is who a session belongs to.
type Person struct {
	Key    string
	Name   string
	Listed bool
}

func personOf(dir *people.Directory, id storage.SessionIdentity) Person {
	m := dir.Resolve(people.Identity{Email: id.Email, HumanID: id.HumanID, AccountUUID: id.AccountUUID})
	if m.Key == "" {
		return Person{Key: UnknownPerson, Name: "Unknown"}
	}
	return Person{Key: m.Key, Name: m.Name, Listed: m.Listed}
}

// sessionPerson resolves one session with the current people list. A list
// that cannot be read counts as empty.
func sessionPerson(store *storage.Store, tool, sessionID string) Person {
	dir, _ := currentPeople()
	id, _ := store.SessionIdentityOf(tool, sessionID)
	return personOf(dir, id)
}

// fillAutoAlignPeople gives AutoAlign rows written without a person (before
// migration 22) their session's person, so per-person views include them.
func fillAutoAlignPeople(store *storage.Store, dir *people.Directory) (int, error) {
	keys, err := store.AutoAlignSessionsWithoutPerson()
	if err != nil || len(keys) == 0 {
		return 0, err
	}
	ids, err := store.SessionIdentities()
	if err != nil {
		return 0, err
	}
	for _, k := range keys {
		p := personOf(dir, ids[k.Tool+"\x00"+k.SessionID])
		if err := store.FillAutoAlignPerson(k.Tool, k.SessionID, p.Key); err != nil {
			return 0, err
		}
	}
	return len(keys), nil
}

// TurnsFor returns the turns of one person. An empty person returns all turns.
func TurnsFor(turns []storage.BehaviourTurn, person string) []storage.BehaviourTurn {
	if person == "" {
		return turns
	}
	out := make([]storage.BehaviourTurn, 0, len(turns))
	for _, t := range turns {
		if t.Person == person {
			out = append(out, t)
		}
	}
	return out
}

// ModelTurns picks the turns to train a person's model on: theirs when they
// have at least MinPersonTurns, otherwise everyone's. personal reports which.
func ModelTurns(turns []storage.BehaviourTurn, person string) (out []storage.BehaviourTurn, personal bool) {
	if person == "" {
		return turns, false
	}
	own := TurnsFor(turns, person)
	if len(own) >= MinPersonTurns {
		return own, true
	}
	return turns, false
}
