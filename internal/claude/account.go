package claude

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"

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

type owner struct {
	AccountUUID string `json:"accountUuid"`
	OrgUUID     string `json:"organizationUuid"`
}

// shouldFork asks Claude to copy the original conversation when resuming
// under a different login. Never edit the transcript or its ownership.
func shouldFork(a core.Account, pr core.Profile, args []string) bool {
	var id string
	for i, arg := range args {
		if arg == "--" {
			break
		}
		flag, value, eq := strings.Cut(arg, "=")
		switch flag {
		case "--fork-session", "--session-id":
			return false
		case "--resume", "-r":
			if !eq && i+1 < len(args) {
				value = args[i+1]
			}
			id = value
		}
	}
	// Leave the picker and name-based resumes to Claude.
	if len(id) != 36 || strings.Trim(id, "0123456789abcdefABCDEF-") != "" {
		return false
	}
	files, _ := filepath.Glob(filepath.Join(configDir(), "projects", "*", id+".jsonl"))
	if len(files) != 1 {
		return false
	}
	f, err := os.Open(files[0])
	if err != nil {
		return false
	}
	defer f.Close()
	// session-owner is in the transcript header, even for very large chats.
	scanner := bufio.NewScanner(io.LimitReader(f, 256<<10))
	for scanner.Scan() {
		var record struct {
			Type string
			owner
		}
		if json.Unmarshal(scanner.Bytes(), &record) != nil || record.Type != "session-owner" || record.AccountUUID == "" {
			continue
		}
		file := stateFile(pr)
		if !a.Native {
			file = filepath.Join(accountDir(a, pr), ".claude.json")
		}
		var login struct{ OAuthAccount owner }
		b, _ := os.ReadFile(file)
		json.Unmarshal(b, &login)
		// On the first launch of a managed account Claude has not populated
		// the new config yet. Preserve the original by forking in that case.
		return login.OAuthAccount != record.owner
	}
	return false
}
