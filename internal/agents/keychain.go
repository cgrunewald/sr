package agents

import (
	"os"
	"path/filepath"
)

// macOS looks for keychains under HOME. In a private home agy finds none, and
// a "Keychain Not Found" dialog opens each time it saves its token.

// fileTokens returns the setting that keeps a managed account's token in its
// data folder. Its home must not reach the user's keychain instead: agy has
// one entry there, so accounts would use and overwrite each other's login.
func fileTokens(data string) string {
	// agy ignores the token file without this marker. It writes the marker
	// itself, except when it used the file only because the keychain failed.
	token := filepath.Join(data, "antigravity-oauth-token-unified")
	if fi, err := os.Stat(token); err == nil && fi.Size() > 0 {
		if f, err := os.OpenFile(token+"-session", os.O_CREATE|os.O_WRONLY, 0600); err == nil {
			f.Close()
		}
	}
	return "AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1"
}

// linkKeychains lets the native account, whose login is in the user's
// keychain, reach it from a private home. It is best effort: other systems
// don't have this folder.
func linkKeychains(home string) {
	rel := filepath.Join("Library", "Keychains")
	// Resolve links: HOME may itself be a private home that is deleted when
	// its session ends.
	src, err := filepath.EvalSymlinks(filepath.Join(os.Getenv("HOME"), rel))
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Join(home, "Library"), 0700); err == nil {
		os.Symlink(src, filepath.Join(home, rel))
	}
}
