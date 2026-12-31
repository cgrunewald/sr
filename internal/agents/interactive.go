package agents

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"sr/internal/core"
)

// Antigravity reads hooks from a single file. Give the process a private
// home that points to the real conversation store. Never edit the user's
// hooks.json. Existing hook definitions are retained for interactive use.
func (p Provider) agyHome(l core.Launch, a core.Account, dir string, interactive bool, handlers map[string]any) (core.Launch, error) {
	data := p.data(a)
	if err := os.MkdirAll(data, 0700); err != nil {
		return l, err
	}
	gem := filepath.Join(dir, ".gemini")
	cfg := filepath.Join(gem, "config")
	if err := os.MkdirAll(cfg, 0700); err != nil {
		return l, err
	}
	if err := os.Symlink(data, filepath.Join(gem, "antigravity-cli")); err != nil {
		return l, err
	}
	// agy reports itself signed out when this marker is missing, even though
	// the token is in the data folder. Link it before it exists too, so that a
	// sign-in from inside the session lands in the account.
	const marker = "antigravity-unified-session"
	if err := os.Symlink(filepath.Join(filepath.Dir(data), marker), filepath.Join(gem, marker)); err != nil {
		return l, err
	}
	if a.Native {
		linkKeychains(dir)
	}
	hooks := map[string]json.RawMessage{}
	if interactive {
		source := filepath.Join(filepath.Dir(p.native()), "config")
		entries, err := os.ReadDir(source)
		if err != nil && !os.IsNotExist(err) {
			return l, err
		}
		for _, e := range entries {
			file := filepath.Join(source, e.Name())
			if e.Name() == "hooks.json" {
				b, err := os.ReadFile(file)
				if err != nil {
					return l, err
				}
				if err = json.Unmarshal(b, &hooks); err != nil || hooks == nil {
					return l, fmt.Errorf("cannot merge Antigravity hooks in %s", file)
				}
			} else if err := os.Symlink(file, filepath.Join(cfg, e.Name())); err != nil {
				return l, err
			}
		}
	}
	if _, exists := hooks["sr-session"]; exists {
		return l, errors.New("Antigravity hook name sr-session already in use")
	}
	hooks["sr-session"], _ = json.Marshal(handlers)
	b, err := json.Marshal(hooks)
	if err != nil {
		return l, err
	}
	if err = os.WriteFile(filepath.Join(cfg, "hooks.json"), b, 0600); err != nil {
		return l, err
	}
	for i, s := range l.Set {
		if strings.HasPrefix(s, "HOME=") {
			l.Set[i] = "HOME=" + dir
			return l, nil
		}
	}
	return l.WithEnv("HOME=" + dir), nil
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }

func (p Provider) Interactive(a core.Account, s *core.Session, args []string, r *core.Resume) (core.Launch, error) {
	l, err := p.Base(a, s.Profile)
	if err != nil {
		return l, err
	}
	exe, err := os.Executable()
	if err != nil {
		return l, err
	}
	command := quote(exe) + " _hook"
	if p == Grok {
		// Other sessions can see this file, but only this launch can use it.
		cmd := "if [ \"$SR_EVENT_FILE\" = " + quote(s.EventFile) + " ]; then " + command + "; fi"
		handlers := []any{map[string]any{"hooks": []any{map[string]string{"type": "command", "command": cmd}}}}
		b, _ := json.Marshal(map[string]any{"hooks": map[string]any{"SessionStart": handlers, "StopFailure": handlers}})
		dir := filepath.Join(p.data(a), "hooks")
		if err = os.MkdirAll(dir, 0700); err != nil {
			return l, err
		}
		f, err := os.CreateTemp(dir, "sr-*.json")
		if err != nil {
			return l, err
		}
		l.Cleanup = func() { os.Remove(f.Name()) }
		_, err = f.Write(b)
		if e := f.Close(); err == nil {
			err = e
		}
		if err != nil {
			l.Cleanup()
			return l, err
		}
	} else {
		dir, err := os.MkdirTemp(filepath.Dir(s.EventFile), "agy-*")
		if err != nil {
			return l, err
		}
		handlers := []any{map[string]string{"type": "command", "command": command}}
		l, err = p.agyHome(l, a, dir, true, map[string]any{"SessionStart": handlers, "PreInvocation": handlers, "Stop": handlers})
		if err != nil {
			os.RemoveAll(dir)
			return l, err
		}
		l.Cleanup = func() { os.RemoveAll(dir) }
		l = l.With("--no-server")
	}
	if r == nil {
		return l.With(args...), nil
	}
	if p == Grok {
		spec := core.ArgSpec{
			Bool:  core.Set("-c", "--continue", "--fork-session", "--always-approve", "--debug", "--disable-web-search", "--fullscreen", "--include-partial-messages", "--minimal", "--no-alt-screen", "--no-memory", "--no-plan", "--no-subagents", "--oauth", "--restore-code", "--verbatim"),
			Strip: core.Set("-c", "--continue", "--fork-session", "--fork", "-s", "--session-id", "-r", "--resume", "--restore-code"),
		}
		l = l.With("--resume", r.SessionID, "--fork-session").With(spec.CarryOver(args)...)
		if r.Prompt != "" {
			l = l.With("--", r.Prompt)
		}
	} else {
		spec := core.ArgSpec{
			Bool:  core.Set("-c", "--continue", "--no-server", "--sandbox", "--dangerously-skip-permissions", "--new-project", "--remote-control"),
			Strip: core.Set("-c", "--continue", "-r", "--resume", "--conversation", "-i", "--prompt-interactive", "--new-project", "--no-server"),
		}
		l = l.With("--conversation", r.SessionID).With(spec.CarryOver(args)...)
		if r.Prompt != "" {
			l = l.With("-i", r.Prompt)
		}
	}
	return l, nil
}

func limited(s string) bool {
	s = strings.ToLower(s)
	for _, pattern := range []string{"rate_limit", "rate limit", "quota exhausted", "quota exceeded", "quota_exceeded", "quota limit", "exhausted your quota", "usage limit", "resource_exhausted", "resource exhausted", "credit limit", "weekly limit", "out of credits", "http 429"} {
		if strings.Contains(s, pattern) {
			return true
		}
	}
	return false
}

func (p Provider) events(line []byte) []core.Event {
	var h struct {
		HookEventName, SessionID           string
		ConversationID, RootConversationID string
		TerminationReason, Error           string
		AgentID                            string
	}
	if json.Unmarshal(line, &h) != nil || h.AgentID != "" {
		return nil
	}
	name := strings.ToLower(strings.ReplaceAll(h.HookEventName, "_", ""))
	id := h.SessionID
	fail := name == "stopfailure"
	if p == Antigravity {
		if h.RootConversationID != "" && h.RootConversationID != h.ConversationID {
			return nil
		}
		id = h.ConversationID
		if name == "preinvocation" {
			name = "sessionstart"
		}
		fail = name == "stop" && h.TerminationReason == "ERROR"
	}
	if id == "" || strings.HasPrefix(id, "-") || strings.ContainsAny(id, "/\\\n\r") || (!fail && name != "sessionstart") {
		return nil
	}
	result := []core.Event{{Kind: core.EventSession, SessionID: id}}
	if fail && limited(h.Error) {
		result = append(result, core.Event{Kind: core.EventLimit, Detail: "rate_limit"})
	}
	return result
}
