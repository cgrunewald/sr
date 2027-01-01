package core

import (
	"os"
	"path/filepath"
)

// Self returns the path of the running sr binary, for commands that must keep
// working after this process or this version is gone, such as hooks.
func Self() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return StablePath(exe), nil
}

// StablePath replaces a path inside a Homebrew version directory,
// <prefix>/Cellar/<formula>/<version>/bin/<name>, with the one under
// <prefix>/opt/<formula>, which Homebrew points at the current version.
// Upgrading deletes the version directory, even while sr is running from it.
// Any other path is returned unchanged.
func StablePath(exe string) string {
	bin := filepath.Dir(exe)
	formula := filepath.Dir(filepath.Dir(bin))
	cellar := filepath.Dir(formula)
	if filepath.Base(bin) != "bin" || filepath.Base(cellar) != "Cellar" {
		return exe
	}
	stable := filepath.Join(filepath.Dir(cellar), "opt", filepath.Base(formula), "bin", filepath.Base(exe))
	if info, err := os.Stat(stable); err != nil || info.IsDir() {
		return exe
	}
	return stable
}
