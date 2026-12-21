package claude

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"sr/internal/core"
)

func TestParseHook(t *testing.T) {
	evs := parseHook([]byte(`{"hook_event_name":"SessionStart","session_id":"S","source":"startup"}`))
	if len(evs) != 1 || evs[0].Kind != core.EventSession || evs[0].SessionID != "S" {
		t.Fatalf("SessionStart: %+v", evs)
	}
	evs = parseHook([]byte(`{"hook_event_name":"StopFailure","session_id":"S","error":"rate_limit"}`))
	if len(evs) != 2 || evs[1].Kind != core.EventLimit {
		t.Fatalf("rate limit: %+v", evs)
	}
	evs = parseHook([]byte(`{"hook_event_name":"StopFailure","session_id":"S","error":"server_error"}`))
	if len(evs) != 1 {
		t.Fatalf("a server error must not trigger a switch: %+v", evs)
	}
}

func TestParseStatusLine(t *testing.T) {
	u, ok := ParseStatusLine([]byte(`{"model":{},"rate_limits":{"five_hour":{"used_percentage":42.5,"resets_at":1798322331},"seven_day":{"used_percentage":0,"resets_at":1798900000}}}`))
	if !ok || len(u.Windows) != 2 {
		t.Fatalf("got %+v ok=%v", u, ok)
	}
	if u.Windows[0].Name != "5h" || u.Windows[0].UsedPercent != 42.5 || u.Windows[0].ResetsAt.Unix() != 1798322331 {
		t.Fatalf("5h window: %+v", u.Windows[0])
	}
	if _, ok := ParseStatusLine([]byte(`{"model":{}}`)); ok {
		t.Fatal("input without rate limits reported usage")
	}
}

func TestParseStream(t *testing.T) {
	parse := NewStreamParser(false, "")
	d := parse([]byte(`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"hi"}}}`))
	if len(d) != 1 || d[0].Delta != "hi" {
		t.Fatalf("delta: %+v", d)
	}
	r := parse([]byte(`{"type":"result","is_error":false,"result":"hi","usage":{"input_tokens":3,"cache_read_input_tokens":10,"cache_creation_input_tokens":5,"output_tokens":1}}`))
	if len(r) != 1 || !r[0].Done || r[0].Err != "" || r[0].OutputTokens != 1 || r[0].InputTokens != 18 || r[0].CachedTokens != 10 {
		t.Fatalf("result: %+v", r)
	}
	l := parse([]byte(`{"type":"result","is_error":true,"result":"Claude usage limit reached. Resets 5pm"}`))
	if len(l) != 1 || !l[0].Limited || l[0].Err == "" {
		t.Fatalf("limit: %+v", l)
	}
}

func TestInteractiveResume(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	p := Provider{}
	acct := core.Account{Provider: "claude", Name: "work", Home: t.TempDir()}
	l, err := p.Interactive(acct, &core.Session{}, []string{"--allow-dangerously-skip-permissions", "--model", "opus", "--resume", "old", "--fork-session", "do the thing"},
		&core.Resume{SessionID: "S1", Prompt: "continue"})
	if err != nil {
		t.Fatal(err)
	}
	if l.Args[0] != "--settings" {
		t.Fatalf("settings must be passed again on resume: %q", l.Args)
	}
	want := []string{"--resume", "S1", "--fork-session", "--allow-dangerously-skip-permissions", "--model", "opus", "--", "continue"}
	if got := l.Args[2:]; !reflect.DeepEqual(got, want) {
		t.Fatalf("args %q, want %q", got, want)
	}
	if got := l.Set[0]; got != "CLAUDE_SECURESTORAGE_CONFIG_DIR="+acct.Home {
		t.Fatalf("account env %q", got)
	}
}

func TestResumeAcrossAccounts(t *testing.T) {
	base := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", base)
	const id = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	project := filepath.Join(base, "projects", "sample")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(project, id+".jsonl"), `{"type":"session-owner","accountUuid":"first","organizationUuid":"org"}`)
	write(filepath.Join(base, ".claude.json"), `{"hasCompletedOnboarding":true,"oauthAccount":{"accountUuid":"first","organizationUuid":"org"},"cachedUsageUtilization":{"seven_day":100}}`)
	write(filepath.Join(base, "settings.json"), "{}")
	a := core.Account{Name: "work", Home: t.TempDir()}
	pr := core.Profile{}
	p := Provider{}
	dir, err := accountConfig(a, pr)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"projects", "settings.json"} {
		if src, err := os.Readlink(filepath.Join(dir, name)); err != nil || src != filepath.Join(base, name) {
			t.Fatalf("missing shared %s: %s, %v", name, src, err)
		}
	}
	state := filepath.Join(dir, ".claude.json")
	if b, err := os.ReadFile(state); err != nil || strings.TrimSpace(string(b)) != `{"hasCompletedOnboarding":true}` {
		t.Fatalf("incorrect private state: %s %v", b, err)
	}
	write(state, `{"oauthAccount":{"accountUuid":"second","organizationUuid":"org"}}`)
	args := []string{"--allow-dangerously-skip-permissions", "--resume", id, "--effort", "high"}
	l, err := p.Interactive(a, &core.Session{}, args, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := append([]string{"--fork-session"}, args...); !reflect.DeepEqual(l.Args[2:], want) {
		t.Fatalf("got %q, want %q", l.Args[2:], want)
	}
	if inspectResume(core.Account{Native: true}, pr, args).fork || inspectResume(a, pr, append(args, "--fork-session")).fork ||
		inspectResume(a, pr, []string{"--", "--resume", id}).fork || !inspectResume(a, pr, []string{"--resume=" + id}).fork {
		t.Fatal("unexpected fork decision")
	}
}

func TestSupervised(t *testing.T) {
	p := Provider{}
	for args, want := range map[string]bool{"": true, "--model x": true, "-p hi": false, "auth status": false, "mcp list": false} {
		var a []string
		if args != "" {
			a = splitFields(args)
		}
		if p.Supervised(a) != want {
			t.Errorf("Supervised(%q) = %v", args, !want)
		}
	}
}

func splitFields(s string) []string {
	var out []string
	cur := ""
	for _, r := range s {
		if r == ' ' {
			out = append(out, cur)
			cur = ""
		} else {
			cur += string(r)
		}
	}
	return append(out, cur)
}

func TestStreamParserReportsUsage(t *testing.T) {
	evs := NewStreamParser(false, "")([]byte(`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","unifiedWindows":{"seven_day":{"utilization":0.4,"resetsAt":1797886800,"status":"allowed"},"five_hour":{"utilization":0.99,"resetsAt":1797800000,"status":"rejected"}}}}`))
	if len(evs) != 1 || evs[0].Usage == nil || len(evs[0].Usage.Windows) != 2 {
		t.Fatalf("got %+v", evs)
	}
	w := evs[0].Usage.Windows
	if w[0].Name != "5h" || w[0].UsedPercent != 100 || w[1].Name != "7d" || w[1].UsedPercent != 40 || w[1].ResetsAt.Unix() != 1797886800 {
		t.Fatalf("windows %+v", w)
	}
}

func TestStreamParserCapAndSchema(t *testing.T) {
	cut := NewStreamParser(false, "")([]byte(`{"type":"stream_event","event":{"type":"message_delta","delta":{"stop_reason":"max_tokens"},"usage":{"input_tokens":2,"output_tokens":20}}}`))
	if len(cut) != 1 || !cut[0].Done || !cut[0].Truncated || cut[0].OutputTokens != 20 {
		t.Fatalf("max_tokens: %+v", cut)
	}
	parse := NewStreamParser(true, "")
	if evs := parse([]byte(`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"chatter"}}}`)); evs != nil {
		t.Fatalf("text must be suppressed when a schema is set: %+v", evs)
	}
	evs := parse([]byte(`{"type":"result","is_error":false,"result":"","structured_output":{"city":"Paris"}}`))
	if len(evs) != 2 || evs[0].Delta != `{"city":"Paris"}` || !evs[1].Done {
		t.Fatalf("structured output: %+v", evs)
	}
}

func TestProfileEnvironment(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	p := Provider{}
	pr := core.Profile{Name: "lean", Dir: t.TempDir()}
	env := func(a core.Account, pr core.Profile) map[string]string {
		l, err := p.Base(a, pr)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]string{}
		for _, kv := range l.Set {
			k, v, _ := strings.Cut(kv, "=")
			m[k] = v
		}
		return m
	}
	// A managed account keeps its own credential whatever the profile.
	managed := env(core.Account{Name: "work", Home: t.TempDir()}, pr)
	if managed["CLAUDE_CONFIG_DIR"] != filepath.Join(managed[secureDirVar], "config", "lean") || managed[secureDirVar] == "" || managed[secureDirVar] == pr.Dir {
		t.Fatalf("managed: %v", managed)
	}
	// The native login must stay keyed to the default config directory.
	native := env(core.Account{Name: "default", Native: true}, pr)
	if v, set := native[secureDirVar]; !set || v != "" || native["CLAUDE_CONFIG_DIR"] != pr.Dir {
		t.Fatalf("native: %v", native)
	}
	if plain := env(core.Account{Name: "default", Native: true}, core.Profile{}); len(plain) != 0 {
		t.Fatalf("default profile on the native account must not set anything: %v", plain)
	}
}

func TestNewProfile(t *testing.T) {
	home := t.TempDir()
	base := filepath.Join(home, ".claude")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("HOME", home)
	os.MkdirAll(filepath.Join(base, "skills", "review"), 0o700)
	os.MkdirAll(filepath.Join(base, "plugins", "cache"), 0o700)
	os.WriteFile(filepath.Join(base, "skills", "review", "SKILL.md"), []byte("s"), 0o600)
	os.WriteFile(filepath.Join(base, "settings.json"), []byte(`{"statusLine":{"command":"mine"}}`), 0o600)
	os.WriteFile(filepath.Join(base, "plugins", "installed_plugins.json"), []byte("{}"), 0o600)
	os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"hasCompletedOnboarding":true}`), 0o600)

	blank, clone := filepath.Join(home, "blank"), filepath.Join(home, "clone")
	os.Mkdir(blank, 0o700)
	os.Mkdir(clone, 0o700)
	p := Provider{}
	if err := p.NewProfile(blank, nil); err != nil {
		t.Fatal(err)
	}
	if err := p.NewProfile(clone, &core.Profile{}); err != nil {
		t.Fatal(err)
	}
	exists := func(parts ...string) bool { _, err := os.Stat(filepath.Join(parts...)); return err == nil }
	// Both share history and skip onboarding; only the clone has the skills.
	for _, dir := range []string{blank, clone} {
		if target, _ := os.Readlink(filepath.Join(dir, "projects")); target != filepath.Join(base, "projects") {
			t.Fatalf("%s: history not shared (projects -> %q)", dir, target)
		}
		if !exists(dir, ".claude.json") {
			t.Fatalf("%s: onboarding state not seeded", dir)
		}
	}
	if exists(blank, "skills") || exists(blank, "settings.json") {
		t.Fatal("blank profile has customisations")
	}
	if !exists(clone, "skills", "review", "SKILL.md") || !exists(clone, "plugins", "installed_plugins.json") {
		t.Fatal("clone is missing customisations")
	}
	// Editing the clone must not touch the original.
	os.WriteFile(filepath.Join(clone, "skills", "review", "SKILL.md"), []byte("changed"), 0o600)
	if b, _ := os.ReadFile(filepath.Join(base, "skills", "review", "SKILL.md")); string(b) != "s" {
		t.Fatal("clone shares skill files with the original")
	}
	if got := userStatusLine(core.Profile{Name: "clone", Dir: clone}); got != "mine" {
		t.Fatalf("status line read from the wrong settings: %q", got)
	}
}
