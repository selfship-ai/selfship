package telemetry

import (
	"fmt"
	"sync"
)

// Provider maps one agent's OpenTelemetry records to observations.
//
// A provider is compiled in and registered from its package's init, like a
// database/sql driver. To add an agent, add a package under providers/ that
// calls Register, and import it where providers are loaded
// (providers/all).
type Provider interface {
	// Name is the pkg/extract tool name the provider's sessions are stored
	// under, such as "claude_code". Hook, bridge and telemetry rows join on it.
	Name() string
	// Match reports whether a record came from this provider's agent.
	Match(res Resource, scope Scope) bool
	// Map turns one record into observations. A record the provider does
	// not use returns none. Map reads only the attributes it needs.
	Map(rec Record) ([]Observation, error)
}

var (
	registryMu sync.RWMutex
	registry   []Provider
)

// Register adds a provider. It panics on a duplicate name, which can only be
// a programming error.
func Register(p Provider) {
	registryMu.Lock()
	defer registryMu.Unlock()
	for _, q := range registry {
		if q.Name() == p.Name() {
			panic(fmt.Sprintf("telemetry: provider %q registered twice", p.Name()))
		}
	}
	registry = append(registry, p)
}

// Providers returns the registered providers in registration order.
func Providers() []Provider {
	registryMu.RLock()
	defer registryMu.RUnlock()
	return append([]Provider(nil), registry...)
}

// Lookup returns the first provider that matches, or nil.
func Lookup(res Resource, scope Scope) Provider {
	registryMu.RLock()
	defer registryMu.RUnlock()
	for _, p := range registry {
		if p.Match(res, scope) {
			return p
		}
	}
	return nil
}

// Result is what Observe made of a batch of records.
type Result struct {
	Observations []Observation
	// Unmatched counts records no provider claimed. They are dropped.
	Unmatched int
	// Failed counts records a provider could not map. They are dropped.
	Failed int
	// Providers names the providers that matched at least one record.
	Providers []string
}

// Observe runs every record through the provider that claims it.
func Observe(records []Record) Result {
	var res Result
	seen := map[string]bool{}
	for _, rec := range records {
		p := Lookup(rec.Resource, rec.Scope)
		if p == nil {
			res.Unmatched++
			continue
		}
		if !seen[p.Name()] {
			seen[p.Name()] = true
			res.Providers = append(res.Providers, p.Name())
		}
		obs, err := p.Map(rec)
		if err != nil {
			res.Failed++
			continue
		}
		res.Observations = append(res.Observations, obs...)
	}
	return res
}
