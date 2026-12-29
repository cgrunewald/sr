// Package codex adapts the Codex CLI to sr.
//
// Account isolation: each managed account gets its own CODEX_HOME holding
// only its login. Everything else in the user's real Codex home (config,
// sessions, skills, state) is symlinked in, so history is shared and a
// session can resume under another account. Managed accounts keep their
// tokens in the OS keyring rather than a plaintext auth.json.
package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"sr/internal/core"
)

type Provider struct{}

func init() { core.Register(Provider{}) }

func (Provider) Name() string            { return "codex" }
func (Provider) LoginArgs() []string     { return []string{"login"} }
func (Provider) LogoutArgs() []string    { return []string{"logout"} }
func (Provider) Executable() string      { return bin() }
func (Provider) UpdateArgs() []string    { return []string{"update"} }
func (Provider) ModelPrefixes() []string { return []string{"codex", "gpt", "o1", "o3", "o4"} }

func bin() string {
	if b := os.Getenv("SR_CODEX_BIN"); b != "" {
		return b
	}
	return "codex"
}

// baseHome is the user's real Codex home, which managed accounts share.
func baseHome() string {
	if d := os.Getenv("SR_CODEX_BASE_HOME"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".codex")
}

// private are the entries that stay per account: the login, and the
// background app-server daemon (its control socket lives in the home, so a
// shared one would serve every account with the first account's login).
var private = core.Set("auth.json", "auth.json.lock", "auth.lock", "app-server-control", "app-server-daemon")

// linkable reports whether a home entry may be a link to a shared copy.
// SQLite resolves a symlinked database to its real path and keeps the
// -wal/-shm files beside it, so those must not be linked.
func linkable(name string) bool {
	return !private[name] && !strings.HasSuffix(name, "-wal") && !strings.HasSuffix(name, "-shm")
}

// syncHome makes the account home a view of the shared configuration: every
// top-level entry is a link to the profile's copy if the profile has one,
// otherwise to the base home's. Entries that are not links (the login, files
// Codex created itself) are left alone.
func syncHome(home string, pr core.Profile) error {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	base := baseHome()
	if err := os.MkdirAll(filepath.Join(base, "sessions"), 0o700); err != nil {
		return err
	}
	want := map[string]string{}
	add := func(dir string) error {
		entries, err := os.ReadDir(dir)
		for _, e := range entries {
			if linkable(e.Name()) {
				want[e.Name()] = filepath.Join(dir, e.Name())
			}
		}
		return err
	}
	if err := add(base); err != nil {
		return err
	}
	if !pr.IsDefault() {
		if err := add(pr.Dir); err != nil {
			return err
		}
		want["sessions"] = filepath.Join(base, "sessions") // history is always shared
	}
	existing, err := os.ReadDir(home)
	if err != nil {
		return err
	}
	for _, e := range existing {
		link := filepath.Join(home, e.Name())
		if e.Type()&os.ModeSymlink == 0 {
			delete(want, e.Name())
			continue
		}
		target, ok := want[e.Name()]
		if cur, _ := os.Readlink(link); ok && cur == target {
			delete(want, e.Name())
			continue
		}
		if err := os.Remove(link); err != nil { // stale, or pointing at another profile
			return err
		}
	}
	for name, target := range want {
		if err := os.Symlink(target, filepath.Join(home, name)); err != nil && !os.IsExist(err) {
			return err
		}
	}
	return nil
}

// ExclusiveProfile is true because a profile is applied by relinking the
// account home, which every process of that account shares. (The home cannot
// be made per profile: Codex keys the stored login to the home's path.)
func (Provider) ExclusiveProfile() bool { return true }

// customisations are what `--from` copies into a new profile.
var customisations = []string{"config.toml", "AGENTS.md", "hooks.json", "skills", "prompts", "rules"}

// NewProfile creates an overlay directory. Any top-level entry placed in it
// (config.toml, skills/, AGENTS.md, ...) replaces the base home's entry.
func (Provider) NewProfile(dir string, from *core.Profile) error {
	if from == nil {
		return nil
	}
	src := baseHome()
	if !from.IsDefault() {
		src = from.Dir
	}
	for _, name := range customisations {
		if err := core.CopyTree(filepath.Join(src, name), filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}

func (Provider) Base(a core.Account, pr core.Profile) (core.Launch, error) {
	l := accountLaunch(a)
	if a.Native {
		if !pr.IsDefault() {
			return l, fmt.Errorf("%s runs in Codex's own home directory and can only use the default profile; sign in a second account with `sr login codex <name>` to use profiles", a)
		}
		return l, nil
	}
	if err := syncHome(a.Home, pr); err != nil {
		return l, err
	}
	return l, nil
}

// Selecting a login is separate from applying a profile. A usage query must
// leave the symlinks of any running session alone.
func accountLaunch(a core.Account) core.Launch {
	l := core.Launch{Bin: bin(), Set: []string{"SR_CODEX_BASE_HOME=" + baseHome()}}
	if a.Native {
		return l
	}
	l.Set = append(l.Set, "CODEX_HOME="+a.Home)
	// macOS always has a Keychain. Linux may have no secret service (for
	// example over SSH), where "auto" falls back to a 0600 file.
	mode := "auto"
	if runtime.GOOS == "darwin" {
		mode = "keyring"
	}
	l.Args = []string{"-c", fmt.Sprintf("cli_auth_credentials_store=%q", mode)}
	return l
}

var subcommands = core.Set("exec", "e", "review", "login", "logout", "mcp", "mcp-server", "app-server",
	"app", "completion", "sandbox", "debug", "apply", "a", "cloud", "features", "exec-server", "update", "help")

var spec = core.ArgSpec{
	Bool: core.Set("--oss", "--full-auto", "--dangerously-bypass-approvals-and-sandbox", "--yolo",
		"--dangerously-bypass-hook-trust", "--search", "--no-alt-screen", "--skip-git-repo-check", "--trust",
		"--worktree", "--strict-config", "--approve-for-me", "--ignore-user-config", "--ignore-rules",
		"--last", "--all", "-h", "--help", "-V", "--version"),
	Multi: core.Set("-i", "--image"),
	Strip: core.Set("--last", "--all"),
}

func (Provider) Supervised(args []string) bool {
	for i, a := range args {
		switch a {
		case "-h", "--help", "-V", "--version":
			return false
		}
		if i == 0 && subcommands[a] {
			return false
		}
	}
	return true
}

func (p Provider) Interactive(a core.Account, s *core.Session, args []string, r *core.Resume) (core.Launch, error) {
	l, err := p.Base(a, s.Profile)
	if err != nil {
		return l, err
	}
	if r == nil {
		s.Resumed = len(args) > 0 && (args[0] == "resume" || args[0] == "fork")
		return l.With(args...), nil
	}
	s.Resumed = true
	// Codex may otherwise open with an update prompt and wait there.
	l = l.With("-c", "check_for_update_on_startup=false", "resume", r.SessionID).With(spec.CarryOver(args)...)
	if r.Prompt != "" {
		l = l.With(r.Prompt)
	}
	return l, nil
}

type meta struct {
	ID        string
	Cwd       string
	Timestamp time.Time
	Subagent  bool
}

func readMeta(path string) (m meta, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return m, false
	}
	defer f.Close()
	line, err := bufio.NewReaderSize(f, 1<<16).ReadBytes('\n')
	if err != nil {
		return m, false
	}
	var rec struct {
		Type    string `json:"type"`
		Payload struct {
			ID        string          `json:"id"`
			Cwd       string          `json:"cwd"`
			Timestamp time.Time       `json:"timestamp"`
			Source    json.RawMessage `json:"source"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &rec) != nil || rec.Type != "session_meta" {
		return m, false
	}
	src := strings.TrimSpace(string(rec.Payload.Source))
	return meta{rec.Payload.ID, rec.Payload.Cwd, rec.Payload.Timestamp, strings.HasPrefix(src, "{")}, true
}

func samePath(a, b string) bool {
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	if err1 != nil || err2 != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return ra == rb
}

// findRollout locates the session log of the running session.
func findRollout(s *core.Session) (path, id string) {
	sessions := filepath.Join(baseHome(), "sessions")
	if s.AgentSessionID != "" {
		m, _ := filepath.Glob(filepath.Join(sessions, "*", "*", "*", "rollout-*-"+s.AgentSessionID+".jsonl"))
		if len(m) > 0 {
			return m[0], s.AgentSessionID
		}
		return "", ""
	}
	pattern := filepath.Join(sessions, "*", "*", "*", "rollout-*.jsonl")
	if !s.Resumed {
		// A new session's log is in a directory named for a nearby date.
		var files []string
		for _, d := range []int{-1, 0, 1} {
			day := s.Started.AddDate(0, 0, d).Format("2006/01/02")
			m, _ := filepath.Glob(filepath.Join(sessions, filepath.FromSlash(day), "rollout-*.jsonl"))
			files = append(files, m...)
		}
		return pickRollout(s, files)
	}
	files, _ := filepath.Glob(pattern)
	return pickRollout(s, files)
}

func pickRollout(s *core.Session, files []string) (path, id string) {
	since := s.Started.Add(-2 * time.Second)
	for _, f := range files {
		fi, err := os.Stat(f)
		if err != nil || fi.ModTime().Before(since) {
			continue
		}
		m, ok := readMeta(f)
		if !ok || m.Subagent || !samePath(m.Cwd, s.Cwd) {
			continue
		}
		if !s.Resumed && m.Timestamp.Before(since) {
			continue // an older session that happens to be active here
		}
		return f, m.ID
	}
	return "", ""
}

// Watch follows the session log, which carries usage after every turn.
func (Provider) Watch(ctx context.Context, a core.Account, s *core.Session, out chan<- core.Event) {
	send := func(ev core.Event) {
		select {
		case out <- ev:
		case <-ctx.Done():
		}
	}
	var path string
	for path == "" {
		var id string
		if path, id = findRollout(s); path != "" {
			send(core.Event{Kind: core.EventSession, SessionID: id, Transcript: path})
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
	// A resumed log already holds the previous account's limit events.
	core.TailLines(ctx, path, s.Resumed, func(line []byte) {
		for _, ev := range ParseRollout(line) {
			send(ev)
		}
	})
}

func windowName(minutes int) string {
	switch {
	case minutes == 300:
		return "5h"
	case minutes == 10080:
		return "7d"
	case minutes > 0 && minutes%1440 == 0:
		return fmt.Sprintf("%dd", minutes/1440)
	case minutes > 0 && minutes%60 == 0:
		return fmt.Sprintf("%dh", minutes/60)
	}
	return fmt.Sprintf("%dm", minutes)
}

// ParseRollout parses one line of a Codex session log.
func ParseRollout(line []byte) []core.Event {
	type win struct {
		Used    float64 `json:"used_percent"`
		Minutes int     `json:"window_minutes"`
		Resets  int64   `json:"resets_at"`
	}
	var rec struct {
		Type    string `json:"type"`
		Payload struct {
			Type       string `json:"type"`
			Message    string `json:"message"`
			RateLimits *struct {
				Primary   *win    `json:"primary"`
				Secondary *win    `json:"secondary"`
				Plan      string  `json:"plan_type"`
				Reached   *string `json:"rate_limit_reached_type"`
			} `json:"rate_limits"`
		} `json:"payload"`
	}
	if !strings.Contains(string(line), `"event_msg"`) || json.Unmarshal(line, &rec) != nil || rec.Type != "event_msg" {
		return nil
	}
	var evs []core.Event
	if rl := rec.Payload.RateLimits; rl != nil {
		u := core.Usage{Plan: rl.Plan}
		for _, w := range []*win{rl.Primary, rl.Secondary} {
			if w == nil {
				continue
			}
			cw := core.Window{Name: windowName(w.Minutes), UsedPercent: w.Used}
			if w.Resets > 0 {
				cw.ResetsAt = time.Unix(w.Resets, 0)
			}
			u.Windows = append(u.Windows, cw)
		}
		evs = append(evs, core.Event{Kind: core.EventUsage, Usage: &u})
		if rl.Reached != nil && *rl.Reached != "" {
			evs = append(evs, core.Event{Kind: core.EventLimit, Detail: *rl.Reached})
		}
	}
	if rec.Payload.Type == "error" && isLimitMessage(rec.Payload.Message) {
		evs = append(evs, core.Event{Kind: core.EventLimit, Detail: rec.Payload.Message})
	}
	return evs
}

func isLimitMessage(msg string) bool {
	low := strings.ToLower(msg)
	return strings.Contains(low, "usage limit") || strings.Contains(low, "rate limit reached")
}

func (Provider) Models() []string { return []string{"default"} }

// HeadlessLimits: codex exec has no way to cap output tokens.
func (Provider) HeadlessLimits() []string { return []string{"max_tokens"} }

var imageExt = map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp"}

func (p Provider) Headless(a core.Account, req core.HeadlessRequest) (core.Launch, core.LineParser, error) {
	l, err := p.Base(a, core.Profile{})
	if err != nil {
		return l, nil, err
	}
	l = l.With("exec")
	if req.Resume != nil {
		l = l.With("resume")
	}
	for i, img := range req.Images {
		path := filepath.Join(req.Tmp, fmt.Sprintf("image-%d%s", i+1, imageExt[img.MediaType]))
		if err := os.WriteFile(path, img.Data, 0o600); err != nil {
			return l, nil, err
		}
		l = l.With("--image=" + path)
	}
	l = l.With("--json", "--skip-git-repo-check", "-c", `sandbox_mode="read-only"`)
	if req.Session == "" {
		l = l.With("--ephemeral")
	}
	if req.Model != "" {
		l = l.With("-m", req.Model)
	}
	if req.Effort != "" {
		l = l.With("-c", fmt.Sprintf("model_reasoning_effort=%q", req.Effort))
	}
	if req.Schema != "" {
		path := filepath.Join(req.Tmp, "schema.json")
		if err := os.WriteFile(path, []byte(req.Schema), 0o600); err != nil {
			return l, nil, err
		}
		l = l.With("--output-schema", path)
	}
	l.Dir = req.Dir
	l.Stdin = req.Prompt
	if req.Resume != nil {
		// The saved session already holds the instructions and history.
		return l.With(req.Resume.ID, "-"), NewExecParser(req.Resume, req.Session != ""), nil
	}
	if req.System != "" {
		// codex exec has no system prompt flag.
		l.Stdin = "Instructions:\n" + req.System + "\n\n" + req.Prompt
	}
	return l.With("-"), NewExecParser(nil, req.Session != ""), nil
}

// Codex names sessions itself and appends to them on resume.
func (Provider) ResumeForks() bool { return false }

func (Provider) ForgetSession(id string) {
	if id == "" || strings.ContainsAny(id, `/\\*?[`) {
		return
	}
	files, _ := filepath.Glob(filepath.Join(baseHome(), "sessions", "*", "*", "*", "rollout-*-"+id+".jsonl"))
	for _, f := range files {
		os.Remove(f)
	}
}

// NewExecParser parses `codex exec --json` output. Codex emits whole
// messages rather than token deltas, and reports usage as the session's
// running total: prev (the session being resumed, if any) is subtracted to
// get this turn's. With save set, the session is reported for later resumes.
func NewExecParser(prev *core.HeadlessSession, save bool) core.LineParser {
	first := true
	var base core.HeadlessSession
	if prev != nil {
		base = *prev
	}
	id := base.ID
	return func(line []byte) []core.HeadlessEvent {
		var m struct {
			Type     string `json:"type"`
			ThreadID string `json:"thread_id"`
			Item     struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"item"`
			Message string `json:"message"`
			Error   struct {
				Message string `json:"message"`
			} `json:"error"`
			Usage struct {
				In     int `json:"input_tokens"`
				Cached int `json:"cached_input_tokens"`
				Out    int `json:"output_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(line, &m) != nil {
			return nil
		}
		switch m.Type {
		case "thread.started":
			if id = m.ThreadID; save && id != "" {
				return []core.HeadlessEvent{{Session: &core.HeadlessSession{ID: id}}}
			}
		case "item.completed":
			if m.Item.Type == "agent_message" && m.Item.Text != "" {
				text := m.Item.Text
				if !first {
					text = "\n\n" + text
				}
				first = false
				return []core.HeadlessEvent{{Delta: text}}
			}
		case "turn.completed":
			ev := core.HeadlessEvent{Done: true, InputTokens: m.Usage.In - base.InputTokens,
				CachedTokens: m.Usage.Cached - base.CachedTokens, OutputTokens: m.Usage.Out - base.OutputTokens}
			if ev.InputTokens < 0 || ev.CachedTokens < 0 || ev.OutputTokens < 0 {
				// Not a running total after all.
				ev.InputTokens, ev.CachedTokens, ev.OutputTokens = m.Usage.In, m.Usage.Cached, m.Usage.Out
			}
			if save && id != "" {
				ev.Session = &core.HeadlessSession{ID: id, InputTokens: m.Usage.In,
					CachedTokens: m.Usage.Cached, OutputTokens: m.Usage.Out}
			}
			return []core.HeadlessEvent{ev}
		case "turn.failed":
			return []core.HeadlessEvent{{Done: true, Err: m.Error.Message, Limited: isLimitMessage(m.Error.Message)}}
		case "error":
			// Not final: codex also reports retries this way.
			return []core.HeadlessEvent{{Err: m.Message, Limited: isLimitMessage(m.Message)}}
		}
		return nil
	}
}
