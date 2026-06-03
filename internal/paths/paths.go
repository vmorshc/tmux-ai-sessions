// Package paths resolves where ccs stores its data, following the XDG spec.
package paths

import (
	"os"
	"path/filepath"
)

// DataDir returns the ccs data directory, honoring $XDG_DATA_HOME and
// defaulting to ~/.local/share/ccs. It creates the directory if missing.
func DataDir() (string, error) {
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".local", "share")
	}
	dir := filepath.Join(base, "ccs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// DBPath returns the path to the ccs sessions DuckDB file.
func DBPath() (string, error) {
	dir, err := DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "sessions.db"), nil
}
