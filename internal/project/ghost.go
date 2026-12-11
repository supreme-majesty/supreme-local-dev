package project

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

const (
	// GhostMarker marks a folder made by Ghost Mode (holds the source path).
	GhostMarker = ".sld/ghost-of"
	// GhostFile holds the Ghost settings of such a folder, if it has any.
	GhostFile = ".sld/ghost.json"
)

// Ghost describes how a ghost clone differs from its original.
type Ghost struct {
	// Database is the clone's own database name ("" = the original's name).
	Database string `json:"database,omitempty"`
	// Renames maps the original's database names to the clone's.
	Renames map[string]string `json:"renames,omitempty"`
	// Seed is set until the clone's database has been migrated and seeded.
	Seed bool `json:"seed,omitempty"`
}

// LoadGhost returns the ghost settings of the project at root, or nil when it
// is not a ghost clone.
func LoadGhost(root string) (*Ghost, error) {
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(GhostMarker))); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	g := &Ghost{}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(GhostFile)))
	if errors.Is(err, fs.ErrNotExist) {
		return g, nil // a clone with its original's database name
	}
	if err != nil {
		return nil, err
	}
	return g, json.Unmarshal(data, g)
}
