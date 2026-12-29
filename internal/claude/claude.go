// Package claude adapts Claude Code to sr.
//
// Account isolation: Claude Code keys its stored login (Keychain entry on
// macOS, .credentials.json on Linux) to CLAUDE_SECURESTORAGE_CONFIG_DIR when
// that variable is set, independently of CLAUDE_CONFIG_DIR. sr points it at
// the account's directory. Claude also caches identity and usage in
// .claude.json, so managed logins need private config state even when
// settings and session history are shared.
package claude

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"sr/internal/core"
	"sr/internal/store"
)

const secureDirVar = "CLAUDE_SECURESTORAGE_CONFIG_DIR"

type Provider struct{}

func init() { core.Register(Provider{}) }

func (Provider) Name() string         { return "claude" }
func (Provider) LoginArgs() []string  { return []string{"auth", "login"} }
func (Provider) LogoutArgs() []string { return []string{"auth", "logout"} }
func (Provider) Executable() string   { return bin() }
func (Provider) UpdateArgs() []string { return []string{"update"} }
func (Provider) ModelPrefixes() []string {
	return []string{"claude", "opus", "sonnet", "haiku", "fable"}
}

func bin() string {
	if b := os.Getenv("SR_CLAUDE_BIN"); b != "" {
		return b
	}
	return "claude"
}

func (Provider) ExclusiveProfile() bool { return false }

// Base selects the credential with the secure-storage variable and the
// profile with CLAUDE_CONFIG_DIR; the two are independent.
func (Provider) Base(a core.Account, pr core.Profile) (core.Launch, error) {
	dir := pr.Dir
	if !a.Native {
		var err error
		dir, err = accountConfig(a, pr)
		if err != nil {
			return core.Launch{}, err
		}
	}
	return loginLaunch(a, dir), nil
}

func loginLaunch(a core.Account, dir string) core.Launch {
	l := core.Launch{
		Bin: bin(),
		// These would override the subscription login.
		Unset: []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"},
	}
	switch {
	case !a.Native:
		l.Set = []string{secureDirVar + "=" + a.Home}
	case dir == "":
		l.Unset = append(l.Unset, secureDirVar)
	default:
		// The native login is keyed to the user's own config directory;
		// keep pointing at it while the profile moves CLAUDE_CONFIG_DIR.
		// Empty means the default ~/.claude.
		l.Set = []string{secureDirVar + "=" + os.Getenv("CLAUDE_CONFIG_DIR")}
	}
	if dir != "" {
		l.Set = append(l.Set, "CLAUDE_CONFIG_DIR="+dir)
	}
	if token := readToken(a); token != "" {
		// Cloud provider settings outrank the token.
		l.Unset = append(l.Unset, "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY")
		l.Set = append(l.Set, "CLAUDE_CODE_OAUTH_TOKEN="+token)
	}
	return l
}

// shared are the history entries every profile links to the default config
// directory, so sessions can be resumed from any profile.
var shared = []string{"projects", "file-history", "sessions", "todos", "tasks", "history.jsonl"}

// customisations are what `--from` copies into a new profile.
var customisations = []string{"settings.json", "CLAUDE.md", "keybindings.json", "skills", "commands",
	"agents", "hooks", "output-styles", "rules"}

func (Provider) NewProfile(dir string, from *core.Profile) error {
	base := configDir()
	if err := os.MkdirAll(filepath.Join(base, "projects"), 0o700); err != nil {
		return err
	}
	for _, name := range shared {
		if _, err := os.Stat(filepath.Join(base, name)); err != nil {
			continue
		}
		if err := os.Symlink(filepath.Join(base, name), filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	// Claude Code keeps onboarding state and project trust in .claude.json:
	// beside the default config directory, but inside a custom one.
	src, state := base, stateFile(core.Profile{})
	if from != nil && !from.IsDefault() {
		src, state = from.Dir, stateFile(*from)
	}
	if err := core.CopyTree(state, filepath.Join(dir, ".claude.json")); err != nil {
		return err
	}
	if from == nil {
		return nil
	}
	for _, name := range customisations {
		if err := core.CopyTree(filepath.Join(src, name), filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	// Plugins: copy the small registry files, share the downloaded content.
	entries, err := os.ReadDir(filepath.Join(src, "plugins"))
	if err != nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Join(dir, "plugins"), 0o700); err != nil {
		return err
	}
	for _, e := range entries {
		from, to := filepath.Join(src, "plugins", e.Name()), filepath.Join(dir, "plugins", e.Name())
		if real, rerr := filepath.EvalSymlinks(from); rerr == nil {
			from = real
		}
		if fi, serr := os.Stat(from); serr == nil && fi.IsDir() {
			err = os.Symlink(from, to)
		} else {
			err = core.CopyTree(from, to)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

var subcommands = core.Set("auth", "mcp", "config", "plugin", "plugins", "update", "upgrade", "doctor",
	"install", "setup-token", "agents", "migrate-installer", "remote-control", "help")

var spec = core.ArgSpec{
	Bool: core.Set("--dangerously-skip-permissions", "--allow-dangerously-skip-permissions", "--verbose",
		"--ide", "--chrome", "--no-chrome", "-p", "--print", "-d", "--debug", "--strict-mcp-config",
		"--disable-slash-commands", "--include-partial-messages", "--replay-user-messages", "--bare",
		"--no-session-persistence", "--brief", "-c", "--continue", "--fork-session", "-h", "--help",
		"-v", "--version", "--ax-screen-reader", "--safe-mode", "--restricted"),
	Multi: core.Set("--add-dir", "--allowedTools", "--allowed-tools", "--disallowedTools",
		"--disallowed-tools", "--tools", "--mcp-config", "--betas", "--plugin-dir", "--file"),
	Strip: core.Set("-c", "--continue", "-r", "--resume", "--session-id", "--fork-session", "--from-pr"),
}

func (Provider) Supervised(args []string) bool {
	for i, a := range args {
		switch a {
		case "-p", "--print", "-h", "--help", "-v", "--version":
			return false
		}
		if i == 0 && subcommands[a] {
			return false
		}
	}
	return true
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func configDir() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude")
}

// userStatusLine returns the status line command from the profile's settings
// so sr's own status line can chain to it.
func userStatusLine(pr core.Profile) string {
	dir := configDir()
	if !pr.IsDefault() {
		dir = pr.Dir
	}
	var s struct {
		StatusLine struct {
			Command string `json:"command"`
		} `json:"statusLine"`
	}
	b, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil || json.Unmarshal(b, &s) != nil {
		return ""
	}
	return s.StatusLine.Command
}

// sessionSettings is passed with --settings on every launch (Claude Code does
// not restore it on resume). It adds sr's hooks and wraps the status line,
// without touching the user's settings files. The bypass mode warning is
// skipped because it would block a handoff. A handoff's transcript is outside
// the working directory, so reading it is allowed explicitly.
func sessionSettings(r *core.Resume) (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	hook := []any{map[string]any{"hooks": []any{map[string]any{
		"type": "command", "command": shellQuote(self) + " _hook",
	}}}}
	settings := map[string]any{
		"hooks":                             map[string]any{"SessionStart": hook, "UserPromptSubmit": hook, "StopFailure": hook},
		"statusLine":                        map[string]any{"type": "command", "command": shellQuote(self) + " _statusline"},
		"skipDangerousModePermissionPrompt": true,
	}
	if r != nil && r.Transcript != "" {
		settings["permissions"] = map[string]any{"allow": []string{"Read(/" + r.Transcript + ")"}}
	}
	b, err := json.Marshal(settings)
	return string(b), err
}

func (p Provider) Interactive(a core.Account, s *core.Session, args []string, r *core.Resume) (core.Launch, error) {
	l, err := p.Base(a, s.Profile)
	if err != nil {
		return l, err
	}
	settings, err := sessionSettings(r)
	if err != nil {
		return l, err
	}
	l = l.WithEnv("SR_STATUSLINE_CHAIN="+userStatusLine(s.Profile)).With("--settings", settings)
	state := accountState(a, s.Profile)
	var untrusted error
	if s.Cwd != "" {
		untrusted = trustFolder(state, s.Cwd)
	}
	if r != nil {
		l = handoff(l, state, args, r)
	} else {
		info := inspectResume(a, s.Profile, args)
		l.Notice = info.notice
		if info.fork {
			l = l.With("--fork-session")
		}
		l = allowBypass(l, args).With(args...)
	}
	if untrusted != nil && l.Notice == "" {
		l.Notice = fmt.Sprintf("Claude may ask whether to trust this folder: %v", untrusted)
	}
	return l, nil
}

// Watch reads the hook records that `sr _hook` appends to the event file.
func (Provider) Watch(ctx context.Context, a core.Account, s *core.Session, out chan<- core.Event) {
	core.TailLines(ctx, s.EventFile, false, func(line []byte) {
		for _, ev := range parseHook(line) {
			select {
			case out <- ev:
			case <-ctx.Done():
			}
		}
	})
}

func parseHook(line []byte) []core.Event {
	var h struct {
		Event     string `json:"hook_event_name"`
		SessionID string `json:"session_id"`
		Path      string `json:"transcript_path"`
		Mode      string `json:"permission_mode"`
		Error     string `json:"error"`
	}
	if json.Unmarshal(line, &h) != nil {
		return nil
	}
	var evs []core.Event
	if h.SessionID != "" {
		// Under a managed login the path runs through that login's directory.
		if h.Path != "" {
			if real, err := filepath.EvalSymlinks(h.Path); err == nil {
				h.Path = real
			}
		}
		evs = append(evs, core.Event{Kind: core.EventSession, SessionID: h.SessionID, Transcript: h.Path, Mode: h.Mode})
	}
	if h.Event == "StopFailure" && h.Error == "rate_limit" {
		evs = append(evs, core.Event{Kind: core.EventLimit, Detail: h.Error})
	}
	return evs
}

// ParseStatusLine extracts subscription usage from Claude Code's status line
// input. ok is false when the input carries no rate-limit data.
func ParseStatusLine(input []byte) (u core.Usage, ok bool) {
	type win struct {
		Used   *float64 `json:"used_percentage"`
		Resets float64  `json:"resets_at"`
	}
	var in struct {
		RateLimits map[string]win `json:"rate_limits"`
	}
	if json.Unmarshal(input, &in) != nil {
		return u, false
	}
	for _, w := range []struct{ key, name string }{{"five_hour", "5h"}, {"seven_day", "7d"}} {
		if v, found := in.RateLimits[w.key]; found && v.Used != nil {
			cw := core.Window{Name: w.name, UsedPercent: *v.Used}
			if v.Resets > 0 {
				cw.ResetsAt = time.Unix(int64(v.Resets), 0)
			}
			u.Windows = append(u.Windows, cw)
		}
	}
	return u, len(u.Windows) > 0
}

// StatusLine implements `sr _statusline`: record usage for the running
// account, then print the user's own status line (or a short default).
func StatusLine(st *store.Store, in io.Reader, out io.Writer) {
	input, _ := io.ReadAll(in)
	provider, account := os.Getenv("SR_PROVIDER"), os.Getenv("SR_ACCOUNT")
	u, ok := ParseStatusLine(input)
	if ok && provider != "" && account != "" {
		st.SetWindows(provider, account, u)
	}
	if chain := os.Getenv("SR_STATUSLINE_CHAIN"); chain != "" {
		cmd := exec.Command("sh", "-c", chain)
		cmd.Stdin = strings.NewReader(string(input))
		cmd.Stdout = out
		if cmd.Run() == nil {
			return
		}
	}
	line := "sr " + account
	for _, w := range u.Windows {
		line += fmt.Sprintf(" · %s %.0f%%", w.Name, w.UsedPercent)
	}
	fmt.Fprintln(out, line)
}

func (Provider) Models() []string         { return []string{"default", "opus", "sonnet", "haiku"} }
func (Provider) HeadlessLimits() []string { return nil }

func (p Provider) Headless(a core.Account, req core.HeadlessRequest) (core.Launch, core.LineParser, error) {
	l, err := p.Base(a, core.Profile{})
	if err != nil {
		return l, nil, err
	}
	system := req.System
	if system == "" {
		system = "You are a helpful assistant."
	}
	// Plain completion: no tools, no slash commands, no MCP servers, nothing
	// saved to session history, and none of the user's hooks (which would
	// slow every request and can inject their own context into it).
	l = l.With("-p", "--output-format", "stream-json", "--include-partial-messages", "--verbose",
		"--disable-slash-commands", "--strict-mcp-config",
		"--settings", `{"disableAllHooks":true}`, "--system-prompt", system)
	switch {
	case req.Session == "":
		l = l.With("--no-session-persistence")
	case req.Resume != nil:
		// A fork leaves the earlier session intact, so the same history
		// can be continued again (a regenerated or edited turn).
		l = l.With("--resume", req.Resume.ID, "--fork-session", "--session-id", req.Session)
	default:
		l = l.With("--session-id", req.Session)
	}
	if req.Model != "" {
		l = l.With("--model", req.Model)
	}
	switch req.Effort {
	case "":
	case "none", "minimal":
		l = l.With("--effort", "low")
	default:
		l = l.With("--effort", req.Effort)
	}
	if req.Schema != "" {
		l = l.With("--json-schema", req.Schema)
	}
	if req.MaxTokens > 0 {
		// The cap covers thinking as well as text (like the API's
		// max_completion_tokens), so a very small one can yield no text.
		l = l.WithEnv(fmt.Sprintf("CLAUDE_CODE_MAX_OUTPUT_TOKENS=%d", req.MaxTokens))
	}
	l.Stdin = req.Prompt
	if len(req.Images) > 0 {
		content := []any{map[string]any{"type": "text", "text": req.Prompt}}
		for _, img := range req.Images {
			content = append(content, map[string]any{"type": "image", "source": map[string]any{
				"type": "base64", "media_type": img.MediaType, "data": base64.StdEncoding.EncodeToString(img.Data),
			}})
		}
		b, err := json.Marshal(map[string]any{"type": "user",
			"message": map[string]any{"role": "user", "content": content}})
		if err != nil {
			return l, nil, err
		}
		l = l.With("--input-format", "stream-json")
		l.Stdin = string(b) + "\n"
	}
	l = l.With("--tools", "")
	l.Dir = req.Dir
	return l, NewStreamParser(req.Schema != "", req.Session), nil
}

func (Provider) ResumeForks() bool { return true }

func (Provider) ForgetSession(id string) {
	if id == "" || strings.ContainsAny(id, `/\*?[`) {
		return
	}
	files, _ := filepath.Glob(filepath.Join(configDir(), "projects", "*", id+".jsonl"))
	for _, f := range files {
		os.Remove(f)
	}
}

type streamUsage struct {
	In         int `json:"input_tokens"`
	CacheRead  int `json:"cache_read_input_tokens"`
	CacheWrite int `json:"cache_creation_input_tokens"`
	Out        int `json:"output_tokens"`
}

func (u streamUsage) fill(ev *core.HeadlessEvent) {
	ev.InputTokens, ev.CachedTokens, ev.OutputTokens = u.In+u.CacheRead+u.CacheWrite, u.CacheRead, u.Out
}

// NewStreamParser parses `claude -p --output-format stream-json`. With
// structured set (a JSON Schema was given), the reply is the validated
// structured output rather than the streamed text. session is the id the run
// saves its conversation under, if any.
func NewStreamParser(structured bool, session string) core.LineParser {
	return func(line []byte) []core.HeadlessEvent {
		var m struct {
			Type  string `json:"type"`
			Event struct {
				Type  string `json:"type"`
				Delta struct {
					Type       string `json:"type"`
					Text       string `json:"text"`
					StopReason string `json:"stop_reason"`
				} `json:"delta"`
				Usage   streamUsage `json:"usage"`
				Message struct {
					Usage streamUsage `json:"usage"`
				} `json:"message"`
			} `json:"event"`
			RateLimit struct {
				Windows map[string]struct {
					Utilization float64 `json:"utilization"` // 0-1
					ResetsAt    int64   `json:"resetsAt"`
					Status      string  `json:"status"`
				} `json:"unifiedWindows"`
			} `json:"rate_limit_info"`
			IsError    bool            `json:"is_error"`
			Result     string          `json:"result"`
			Structured json.RawMessage `json:"structured_output"`
			Usage      streamUsage     `json:"usage"`
		}
		if json.Unmarshal(line, &m) != nil {
			return nil
		}
		switch m.Type {
		case "rate_limit_event":
			var u core.Usage
			for _, w := range []struct{ key, name string }{{"five_hour", "5h"}, {"seven_day", "7d"}} {
				v, ok := m.RateLimit.Windows[w.key]
				if !ok {
					continue
				}
				cw := core.Window{Name: w.name, UsedPercent: v.Utilization * 100}
				if v.Status == "rejected" {
					cw.UsedPercent = 100
				}
				if v.ResetsAt > 0 {
					cw.ResetsAt = time.Unix(v.ResetsAt, 0)
				}
				u.Windows = append(u.Windows, cw)
			}
			if len(u.Windows) > 0 {
				return []core.HeadlessEvent{{Usage: &u}}
			}
		case "stream_event":
			switch {
			case m.Event.Type == "message_start":
				// Prompt size, in case the run is cut short before the result.
				var ev core.HeadlessEvent
				m.Event.Message.Usage.fill(&ev)
				ev.OutputTokens = 0
				if ev.InputTokens == 0 {
					return nil
				}
				return []core.HeadlessEvent{ev}
			case m.Event.Type == "content_block_delta" && m.Event.Delta.Type == "text_delta" &&
				m.Event.Delta.Text != "" && !structured:
				return []core.HeadlessEvent{{Delta: m.Event.Delta.Text}}
			case m.Event.Type == "message_delta" && m.Event.Delta.StopReason == "max_tokens":
				// Claude Code would retry the turn; the caller asked for a cap.
				ev := core.HeadlessEvent{Done: true, Truncated: true}
				m.Event.Usage.fill(&ev)
				return []core.HeadlessEvent{ev}
			}
		case "result":
			ev := core.HeadlessEvent{Done: true}
			m.Usage.fill(&ev)
			if m.IsError {
				ev.Err = m.Result
				if ev.Err == "" {
					ev.Err = "claude reported an error"
				}
				low := strings.ToLower(m.Result)
				ev.Limited = strings.Contains(low, "limit reached") || strings.Contains(low, "usage limit") ||
					strings.Contains(low, "rate limit")
				return []core.HeadlessEvent{ev}
			}
			if session != "" {
				ev.Session = &core.HeadlessSession{ID: session}
			}
			if structured {
				out := string(m.Structured)
				if out == "" || out == "null" {
					out = m.Result
				}
				return []core.HeadlessEvent{{Delta: out}, ev}
			}
			return []core.HeadlessEvent{ev}
		}
		return nil
	}
}
