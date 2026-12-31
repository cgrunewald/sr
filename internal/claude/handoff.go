package claude

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"sr/internal/core"
)

const allowSkip = "--allow-dangerously-skip-permissions"

// flagged reports whether args contain one of the flags before any "--".
func flagged(args []string, flags ...string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if name, _, _ := strings.Cut(a, "="); slices.Contains(flags, name) {
			return true
		}
	}
	return false
}

// DefaultArgs makes bypass mode selectable. It does not turn it on.
func (Provider) DefaultArgs() []string { return []string{allowSkip} }

// AllowsDefault leaves the bypass option out where Claude refuses it: in
// restricted mode and as root.
func (Provider) AllowsDefault(flag string, args []string) bool {
	return flag != allowSkip || !flagged(args, "--restricted") && os.Geteuid() != 0
}

// accountState is the .claude.json that a launch of this account reads.
func accountState(a core.Account, pr core.Profile) string {
	if a.Native {
		return stateFile(pr)
	}
	return filepath.Join(accountDir(a, pr), ".claude.json")
}

// handoff starts a new session that continues r. Claude cannot do this with
// --resume: a session belongs to the login that started it, and under any
// other login Claude stops at a dialog, even with --fork-session. Instead the
// prompt names the transcript, and the new session reads it.
func handoff(l core.Launch, state string, args []string, r *core.Resume) core.Launch {
	if r.Mode == "bypassPermissions" && !flagged(args, allowSkip) && (Provider{}).AllowsDefault(allowSkip, args) {
		l = l.With(allowSkip)
	}
	if !flagged(args, "--chrome", "--no-chrome") && !chromeOnboarded(state) {
		l = l.With("--no-chrome") // or Claude may stop to introduce it
	}
	carry := spec
	if r.Mode != "" {
		// The mode may have changed since the launch.
		l = l.With("--permission-mode", r.Mode)
		carry.Strip = core.Set("--permission-mode", "--dangerously-skip-permissions")
		for flag := range spec.Strip {
			carry.Strip[flag] = true
		}
	}
	l = l.With(carry.CarryOver(args)...)
	if r.Prompt != "" {
		l = l.With("--", r.Prompt)
	}
	return l
}

func chromeOnboarded(state string) bool {
	var s struct{ HasCompletedClaudeInChromeOnboarding bool }
	b, err := os.ReadFile(state)
	return err == nil && json.Unmarshal(b, &s) == nil && s.HasCompletedClaudeInChromeOnboarding
}

// trustFolder records in Claude's state file that dir is trusted, as
// accepting the trust dialog does. Running Claude processes share the file,
// so this follows their protocol: a lock directory, then an atomic rename.
func trustFolder(file, dir string) error {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	if real, err := filepath.EvalSymlinks(file); err == nil {
		file = real
	}
	if _, trusted, err := withTrust(file, dir); err != nil || trusted {
		return err
	}
	unlock, err := lockState(file + ".lock")
	if err != nil {
		return err
	}
	defer unlock()
	// Read again: the file may have changed while waiting.
	b, trusted, err := withTrust(file, dir)
	if err != nil || trusted {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".claude.json.tmp.sr-*") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(b)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}

// withTrust returns the state with dir trusted, or trusted if it already is.
// Everything else is carried over as raw JSON.
func withTrust(file, dir string) (out []byte, trusted bool, err error) {
	b, err := os.ReadFile(file)
	if err != nil && !os.IsNotExist(err) {
		return nil, false, err
	}
	object := func(raw []byte) map[string]json.RawMessage {
		var m map[string]json.RawMessage
		if len(raw) > 0 && err == nil {
			err = json.Unmarshal(raw, &m)
		}
		if m == nil {
			m = map[string]json.RawMessage{}
		}
		return m
	}
	err = nil // no file yet is an empty state
	state := object(b)
	projects := object(state["projects"])
	project := object(projects[dir])
	if err != nil {
		return nil, false, fmt.Errorf("reading %s: %w", file, err)
	}
	if string(project["hasTrustDialogAccepted"]) == "true" {
		return nil, true, nil
	}
	encode := func(v any) []byte {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if e := enc.Encode(v); err == nil {
			err = e
		}
		return buf.Bytes()
	}
	project["hasTrustDialogAccepted"] = json.RawMessage("true")
	projects[dir] = encode(project)
	state["projects"] = encode(projects)
	out = encode(state)
	return out, false, err
}

func lockState(lock string) (unlock func(), err error) {
	const stale = 10 * time.Second // Claude's own limit
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if err = os.Mkdir(lock, 0o700); err == nil {
			return func() { os.Remove(lock) }, nil
		}
		if !os.IsExist(err) {
			return nil, err
		}
		if fi, serr := os.Stat(lock); serr == nil && time.Since(fi.ModTime()) > stale {
			os.Remove(lock)
			continue
		}
		if time.Now().After(deadline) {
			return nil, errors.New("Claude's settings are locked by another process")
		}
	}
}
