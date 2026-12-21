package claude

import (
	"encoding/json"
	"os"
	"path/filepath"

	"sr/internal/core"
)

func accountDir(a core.Account, pr core.Profile) string {
	return filepath.Join(a.Home, "config", pr.String())
}

func stateFile(pr core.Profile) string {
	if !pr.IsDefault() {
		return filepath.Join(pr.Dir, ".claude.json")
	}
	if os.Getenv("CLAUDE_CONFIG_DIR") != "" {
		return filepath.Join(configDir(), ".claude.json")
	}
	return filepath.Join(filepath.Dir(configDir()), ".claude.json")
}

// accountConfig keeps Claude's identity and usage caches private, but gives
// the login the same settings and local transcripts as the selected profile.
func accountConfig(a core.Account, pr core.Profile) (string, error) {
	dir := accountDir(a, pr)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	src := configDir()
	if !pr.IsDefault() {
		src = pr.Dir
	}
	if err := os.MkdirAll(filepath.Join(configDir(), "projects"), 0o700); err != nil {
		return "", err
	}
	link := func(base, name string) error {
		source := filepath.Join(base, name)
		if _, err := os.Stat(source); os.IsNotExist(err) {
			return nil
		} else if err != nil {
			return err
		}
		if err := os.Symlink(source, filepath.Join(dir, name)); err != nil && !os.IsExist(err) {
			return err
		}
		return nil
	}
	for _, name := range shared {
		if err := link(configDir(), name); err != nil {
			return "", err
		}
	}
	for _, name := range append(customisations, "plugins") {
		if err := link(src, name); err != nil {
			return "", err
		}
	}
	return dir, seedPreferences(stateFile(pr), filepath.Join(dir, ".claude.json"))
}

// Copy only preferences and project setup on first use. Claude fills in the
// account metadata from its own login. Never seed it from another account.
func seedPreferences(src, dst string) error {
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		return err
	}
	b, err := os.ReadFile(src)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var state map[string]json.RawMessage
	if err := json.Unmarshal(b, &state); err != nil {
		return err
	}
	prefs := make(map[string]json.RawMessage)
	for _, k := range []string{"hasCompletedOnboarding", "lastOnboardingVersion", "theme", "projects", "mcpServers",
		"shiftEnterKeyBindingInstalled", "preferredNotifChannel", "migrationVersion"} {
		if v, ok := state[k]; ok {
			prefs[k] = v
		}
	}
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if os.IsExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	return json.NewEncoder(f).Encode(prefs)
}
