package codex

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"sr/internal/core"
)

// A token_count line as written by codex-cli 0.172.0.
const tokenCount = `{"timestamp":"2026-12-19T22:29:00Z","type":"event_msg","payload":{"type":"token_count","rate_limits":{"limit_id":"codex","primary":{"used_percent":12.0,"window_minutes":300,"resets_at":1798322331},"secondary":{"used_percent":40.0,"window_minutes":10080,"resets_at":1798900000},"plan_type":"pro","rate_limit_reached_type":null}}}`

func TestParseRollout(t *testing.T) {
	evs := ParseRollout([]byte(tokenCount))
	if len(evs) != 1 || evs[0].Kind != core.EventUsage {
		t.Fatalf("got %+v", evs)
	}
	u := evs[0].Usage
	if u.Plan != "pro" || len(u.Windows) != 2 || u.Windows[0].Name != "5h" || u.Windows[1].Name != "7d" ||
		u.Windows[0].UsedPercent != 12 || u.Windows[0].ResetsAt.Unix() != 1798322331 {
		t.Fatalf("usage %+v", u)
	}

	reached := `{"type":"event_msg","payload":{"type":"token_count","rate_limits":{"primary":{"used_percent":100,"window_minutes":300,"resets_at":1},"rate_limit_reached_type":"rate_limit_reached"}}}`
	evs = ParseRollout([]byte(reached))
	if len(evs) != 2 || evs[1].Kind != core.EventLimit {
		t.Fatalf("limit: %+v", evs)
	}
	evs = ParseRollout([]byte(`{"type":"event_msg","payload":{"type":"error","message":"You've hit your usage limit. Try again at 5pm."}}`))
	if len(evs) != 1 || evs[0].Kind != core.EventLimit {
		t.Fatalf("error message: %+v", evs)
	}
	if evs := ParseRollout([]byte(`{"type":"response_item","payload":{"type":"message"}}`)); evs != nil {
		t.Fatalf("unrelated line produced %+v", evs)
	}
}

func TestSyncHomeKeepsLoginPrivate(t *testing.T) {
	base, home := t.TempDir(), filepath.Join(t.TempDir(), "acct")
	t.Setenv("SR_CODEX_BASE_HOME", base)
	for _, f := range []string{"auth.json", "config.toml", "state_5.sqlite", "state_5.sqlite-wal"} {
		os.WriteFile(filepath.Join(base, f), []byte("x"), 0o600)
	}
	os.Mkdir(filepath.Join(base, "app-server-control"), 0o700)
	if err := syncHome(home, core.Profile{}); err != nil {
		t.Fatal(err)
	}
	for name, linked := range map[string]bool{
		"config.toml": true, "state_5.sqlite": true, "sessions": true,
		"auth.json": false, "state_5.sqlite-wal": false, "app-server-control": false,
	} {
		_, err := os.Lstat(filepath.Join(home, name))
		if (err == nil) != linked {
			t.Errorf("%s: linked=%v, want %v", name, err == nil, linked)
		}
	}
	// A login written into the account home must not reach the base home.
	os.WriteFile(filepath.Join(home, "auth.json"), []byte("secret"), 0o600)
	if b, _ := os.ReadFile(filepath.Join(base, "auth.json")); string(b) != "x" {
		t.Fatal("account login leaked into the shared home")
	}
}

func TestFindRollout(t *testing.T) {
	base, cwd := t.TempDir(), t.TempDir()
	t.Setenv("SR_CODEX_BASE_HOME", base)
	now := time.Now()
	dir := filepath.Join(base, "sessions", now.Format("2006/01/02"))
	os.MkdirAll(dir, 0o700)
	write := func(id, cwd, source string, ts time.Time) {
		line := `{"type":"session_meta","payload":{"id":"` + id + `","cwd":"` + cwd + `","timestamp":"` +
			ts.UTC().Format(time.RFC3339) + `","source":` + source + "}}\n"
		os.WriteFile(filepath.Join(dir, "rollout-x-"+id+".jsonl"), []byte(line), 0o600)
	}
	write("other-dir", t.TempDir(), `"cli"`, now)
	write("subagent", cwd, `{"subagent":{"other":"guardian"}}`, now)
	write("older", cwd, `"cli"`, now.Add(-time.Hour))
	write("mine", cwd, `"cli"`, now)

	s := &core.Session{Cwd: cwd, Started: now}
	if _, id := findRollout(s); id != "mine" {
		t.Fatalf("found %q, want mine", id)
	}
	s.AgentSessionID = "older"
	if _, id := findRollout(s); id != "older" {
		t.Fatalf("by id: found %q", id)
	}
}

func TestInteractiveResume(t *testing.T) {
	t.Setenv("SR_CODEX_BASE_HOME", t.TempDir())
	s := &core.Session{}
	l, err := Provider{}.Interactive(core.Account{Native: true}, s, []string{"-m", "gpt-5", "--search", "fix it"},
		&core.Resume{SessionID: "S1", Prompt: "continue"})
	if err != nil {
		t.Fatal(err)
	}
	// The update prompt would leave an unattended handoff waiting.
	want := []string{"-c", "check_for_update_on_startup=false", "resume", "S1", "-m", "gpt-5", "--search", "continue"}
	if !reflect.DeepEqual(l.Args, want) || !s.Resumed {
		t.Fatalf("args %q resumed=%v, want %q", l.Args, s.Resumed, want)
	}
}

func TestExecParser(t *testing.T) {
	p := NewExecParser(nil, false)
	a := p([]byte(`{"type":"item.completed","item":{"type":"agent_message","text":"one"}}`))
	b := p([]byte(`{"type":"item.completed","item":{"type":"agent_message","text":"two"}}`))
	if a[0].Delta != "one" || b[0].Delta != "\n\ntwo" {
		t.Fatalf("deltas %q %q", a[0].Delta, b[0].Delta)
	}
	d := p([]byte(`{"type":"turn.completed","usage":{"input_tokens":5,"output_tokens":2}}`))
	if !d[0].Done || d[0].InputTokens != 5 {
		t.Fatalf("done %+v", d)
	}
	f := p([]byte(`{"type":"turn.failed","error":{"message":"You've hit your usage limit"}}`))
	if !f[0].Done || !f[0].Limited {
		t.Fatalf("failed %+v", f)
	}
}

func TestProfileOverlay(t *testing.T) {
	base, home, prof := t.TempDir(), filepath.Join(t.TempDir(), "acct"), t.TempDir()
	t.Setenv("SR_CODEX_BASE_HOME", base)
	os.WriteFile(filepath.Join(base, "config.toml"), []byte("base"), 0o600)
	os.WriteFile(filepath.Join(base, "AGENTS.md"), []byte("base"), 0o600)
	os.WriteFile(filepath.Join(prof, "config.toml"), []byte("profile"), 0o600)
	os.Mkdir(filepath.Join(prof, "skills"), 0o700)
	os.Mkdir(filepath.Join(prof, "sessions"), 0o700) // must not shadow shared history
	read := func(name string) string { b, _ := os.ReadFile(filepath.Join(home, name)); return string(b) }
	target := func(name string) string { s, _ := os.Readlink(filepath.Join(home, name)); return s }

	pr := core.Profile{Name: "lean", Dir: prof}
	if err := syncHome(home, pr); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(home, "auth.json"), []byte("login"), 0o600)
	if read("config.toml") != "profile" || read("AGENTS.md") != "base" {
		t.Fatalf("overlay: config=%q agents=%q", read("config.toml"), read("AGENTS.md"))
	}
	if target("skills") != filepath.Join(prof, "skills") || target("sessions") != filepath.Join(base, "sessions") {
		t.Fatalf("skills -> %q, sessions -> %q", target("skills"), target("sessions"))
	}
	// Back to the default profile: the overlay goes away, the login stays.
	if err := syncHome(home, core.Profile{}); err != nil {
		t.Fatal(err)
	}
	if read("config.toml") != "base" || read("auth.json") != "login" {
		t.Fatalf("after reset: config=%q auth=%q", read("config.toml"), read("auth.json"))
	}
	if _, err := os.Lstat(filepath.Join(home, "skills")); err == nil {
		t.Fatal("profile-only entry survived the switch back to default")
	}
	if _, err := (Provider{}).Base(core.Account{Name: "default", Native: true}, pr); err == nil {
		t.Fatal("a profile on the native account must be refused, not applied to the real home")
	}
}
