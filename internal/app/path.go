package app

import (
	"os"
	"path/filepath"
	"strings"
)

// Form inputs and quoted CLI paths do not pass through shell tilde expansion.
// Expand only the current user's home prefix, preserving ordinary file names.
func expandHomePath(path string) (string, error) {
	if path != "~" && !strings.HasPrefix(path, "~/") && !(os.PathSeparator == '\\' && strings.HasPrefix(path, `~\`)) {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if path == "~" {
		return home, nil
	}
	return filepath.Join(home, path[2:]), nil
}
