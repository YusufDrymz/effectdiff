package finding

import (
	"errors"
	"fmt"
	"os"

	"go.yaml.in/yaml/v3"
)

// Accepted is a difference that is intended. The file with them is committed
// and reviewed like code.
type Accepted struct {
	Fingerprint string `yaml:"fingerprint" json:"fingerprint"`
	Request     string `yaml:"request" json:"request"`
	Change      string `yaml:"change" json:"change"`
	Reason      string `yaml:"reason" json:"reason"`
}

const acceptedHeader = "# Intended differences, written by \"effectdiff accept\". An entry stops counting\n# as soon as the behaviour changes again.\n"

// LoadAccepted reads the file, which does not have to exist.
func LoadAccepted(path string) ([]Accepted, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Accepted
	if err := yaml.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return out, nil
}

// SaveAccepted writes the file.
func SaveAccepted(path string, all []Accepted) error {
	data, err := yaml.Marshal(all)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append([]byte(acceptedHeader), data...), 0o644)
}

// Accept removes the intended differences from found. unused are entries that
// match nothing any more.
func Accept(found []Finding, accepted []Accepted) (open, intended []Finding, unused []Accepted) {
	known, used := map[string]bool{}, map[string]bool{}
	for _, a := range accepted {
		known[a.Fingerprint] = true
	}
	for _, f := range found {
		if known[f.Fingerprint] {
			used[f.Fingerprint] = true
			intended = append(intended, f)
		} else {
			open = append(open, f)
		}
	}
	for _, a := range accepted {
		if !used[a.Fingerprint] {
			unused = append(unused, a)
		}
	}
	return open, intended, unused
}
