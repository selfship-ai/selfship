package config

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"

	"github.com/selfship-ai/selfship/pkg/people"
)

// LoadPeople reads the people: section of config.yml. A missing file or
// section lists nobody. SaveDocument leaves the section as it is.
func LoadPeople(path string) (*people.Directory, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return people.New(nil)
		}
		return nil, err
	}
	var doc struct {
		People []people.Person `yaml:"people"`
	}
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("people: %w", err)
	}
	return people.New(doc.People)
}
