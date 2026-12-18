package catalog

// blueprints.go — the signed flavor index served from blueprints/<channel>/.

import (
	"fmt"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// FlavorIndex is the parsed blueprints/<channel>/index.toml.
type FlavorIndex struct {
	Schema  int      `toml:"schema" json:"schema"`
	Flavors []Flavor `toml:"flavor" json:"flavors"`
}

// Flavor is one installable PeacockOS flavor entry.
type Flavor struct {
	ID          string `toml:"id" json:"id"`
	Name        string `toml:"name" json:"name"`
	Description string `toml:"description" json:"description,omitempty"`
	Preview     string `toml:"preview" json:"preview,omitempty"`
}

// ParseFlavorIndex parses the flavor index.
func ParseFlavorIndex(data []byte) (*FlavorIndex, error) {
	var idx FlavorIndex
	if err := toml.Unmarshal(data, &idx); err != nil {
		return nil, fmt.Errorf("parse blueprint index: %w", err)
	}
	seen := make(map[string]bool, len(idx.Flavors))
	for i := range idx.Flavors {
		f := &idx.Flavors[i]
		f.ID = strings.TrimSpace(f.ID)
		if f.ID == "" {
			return nil, fmt.Errorf("blueprint index: flavor %d has no id", i)
		}
		if seen[f.ID] {
			return nil, fmt.Errorf("blueprint index: duplicate flavor %q", f.ID)
		}
		seen[f.ID] = true
		if f.Name == "" {
			f.Name = f.ID
		}
	}
	return &idx, nil
}

// Find returns the flavor with the given id, case-insensitively.
func (idx *FlavorIndex) Find(id string) *Flavor {
	if idx == nil {
		return nil
	}
	for i := range idx.Flavors {
		if strings.EqualFold(idx.Flavors[i].ID, id) {
			return &idx.Flavors[i]
		}
	}
	return nil
}
