package agents

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sr/internal/core"
	"sr/internal/pool"
	"sr/internal/store"
)

func isolate(t *testing.T) *store.Store {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GROK_HOME", "")
	t.Setenv("SR_HOME", t.TempDir())
	t.Setenv("SR_GROK_BIN", "/missing/grok")
	t.Setenv("SR_ANTIGRAVITY_BIN", "/missing/agy")
	st, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestDiscoverAfterInstall(t *testing.T) {
	st := isolate(t)
	if _, err := st.Accounts(); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Account("grok", "default"); err == nil {
		t.Fatal("added missing grok")
	}
	t.Setenv("SR_GROK_BIN", "/usr/bin/true")
	if a, err := st.Account("grok", "default"); err != nil || !a.Native {
		t.Fatalf("native account %+v %v", a, err)
	}
	if err := st.RemoveAccount("grok", "default"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Account("grok", "default"); err == nil {
		t.Fatal("resurrected forgotten login")
	}
}

func TestUsage(t *testing.T) {
	u, err := Antigravity.parseUsage([]byte(`{"status":"SUCCESS","command":{"data":{"groups":[
 {"name":"Gemini Models","buckets":[{"id":"gemini-weekly","remaining_fraction":0,"reset_time":"2099-01-01T00:00:00Z"},{"id":"gemini-5h","disabled":true,"remaining_fraction":1}]},
 {"name":"Claude","buckets":[{"id":"3p-weekly","remaining_fraction":0.75,"reset_time":"2099-02-01T00:00:00Z"},{"id":"3p-5h","remaining_fraction":1}]}]}}}`))
	if err != nil || len(u.Windows) != 3 || u.Windows[1].UsedPercent != 25 || u.Windows[2].UsedPercent != 0 {
		t.Fatalf("%+v %v", u, err)
	}
	st := isolate(t)
	t.Setenv("SR_ANTIGRAVITY_BIN", "/usr/bin/true")
	if err := st.SetWindows("antigravity", "default", u); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Pick(st, Antigravity, core.Profile{}, nil); err == nil {
		t.Fatal("Gemini quota exhausted")
	}
	if _, err := pool.Pick(st, Antigravity, core.Profile{}, nil, "--model=claude-opus"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Pick(st, Antigravity, core.Profile{}, nil, "--model", "gpt-5"); err != nil {
		t.Fatal(err)
	}
	blank := core.Usage{}
	pool.MarkLimited(Antigravity, &blank, []string{"--model", "claude-opus"}, time.Now(), 30*time.Minute)
	if blank.ForGroup("gemini-").AvailableAt(time.Now()).After(time.Now()) || !blank.ForGroup("3p-").AvailableAt(time.Now()).After(time.Now()) {
		t.Fatal("account-wide ban on a group limit", blank)
	}
	v, err := Grok.parseUsage([]byte(`{"status":"ok","period":"weekly","plan":"SuperGrok","usedPercent":100,"resetsAt":"2099-01-01T00:00:00Z"}`))
	if err != nil || v.Plan != "SuperGrok" || v.MaxUsed(time.Now()) != 100 || !v.AvailableAt(time.Now()).After(time.Now()) {
		t.Fatal(v, err)
	}
	for _, p := range []Provider{Grok, Antigravity} {
		if _, err := p.parseUsage([]byte(`{"status":"unauthenticated"}`)); err == nil {
			t.Fatal("accepted missing usage")
		}
	}
}

func TestHookParsing(t *testing.T) {
	for _, tc := range []struct {
		p     Provider
		line  string
		count int
	}{
		{Grok, `{"hookEventName":"session_start","sessionId":"id"}`, 1},
		{Grok, `{"hookEventName":"stop_failure","sessionId":"id","error":"rate_limit"}`, 2},
		{Grok, `{"hookEventName":"StopFailure","sessionId":"id","error":"server_error"}`, 1},
		{Antigravity, `{"hookEventName":"Stop","conversationId":"id","rootConversationId":"sub","terminationReason":"ERROR","error":"quota exceeded"}`, 0},
		{Antigravity, `{"hookEventName":"Stop","conversationId":"id","terminationReason":"NO_TOOL_CALL","error":"rate limit"}`, 0},
		{Antigravity, `{"hookEventName":"Stop","conversationId":"id","terminationReason":"ERROR","error":"RESOURCE_EXHAUSTED"}`, 2},
	} {
		got := tc.p.events([]byte(tc.line))
		if len(got) != tc.count || len(got) > 0 && got[0].SessionID != "id" || len(got) == 2 && got[1].Kind != core.EventLimit {
			t.Errorf("%s: %+v", tc.line, got)
		}
	}
}

func TestProfilesAndHistory(t *testing.T) {
	isolate(t)
	for _, p := range []Provider{Grok, Antigravity} {
		a := core.Account{Provider: p.Name(), Name: "work", Home: t.TempDir()}
		pr := core.Profile{Name: "custom", Dir: t.TempDir()}
		if err := p.NewProfile(pr.Dir, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := p.Base(a, pr); err != nil {
			t.Fatal(err)
		}
		if target, err := os.Readlink(filepath.Join(p.data(a), p.settings())); err != nil || target != filepath.Join(pr.Dir, p.settings()) {
			t.Fatalf("%q %v", target, err)
		}
		if _, err := p.Base(a, core.Profile{}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(filepath.Join(p.data(a), p.settings())); !os.IsNotExist(err) {
			t.Fatal("stale profile")
		}
		name := "sessions"
		if p == Antigravity {
			name = "conversations"
		}
		if target, err := os.Readlink(filepath.Join(p.data(a), name)); err != nil || target != filepath.Join(p.native(), name) {
			t.Fatal("history not shared")
		}
		for _, args := range [][]string{{"login"}, {"usage", "--json"}, {"-p", "hi"}, {"--help"}} {
			if p.Supervised(args) {
				t.Error("supervising", args)
			}
		}
	}
}

func TestHeadless(t *testing.T) {
	isolate(t)
	t.Setenv("SR_ANTIGRAVITY_BIN", "/usr/bin/true")
	t.Setenv("SR_GROK_BIN", "/usr/bin/true")
	for _, p := range []Provider{Antigravity, Grok} {
		r := core.HeadlessRequest{Prompt: "Hello", Tmp: t.TempDir(), Model: "selected", System: "instructions", Schema: "{}"}
		l, parse, err := p.Headless(core.Account{Native: true}, r)
		if err != nil {
			t.Fatal(err)
		}
		if err := l.Cmd(context.Background()).Run(); err != nil {
			t.Fatal(err)
		}
		args := strings.Join(l.Args, " ")
		if !strings.Contains(args, "--output-format json") || !strings.Contains(args, "--model selected") {
			t.Fatal(args)
		}
		// Some Grok models ignore a replaced system prompt.
		sent := args
		if p == Grok {
			b, err := os.ReadFile(filepath.Join(r.Tmp, "prompt.txt"))
			if err != nil {
				t.Fatal(err)
			}
			sent = string(b)
		}
		if !strings.Contains(sent, "instructions\n\nHello") {
			t.Fatalf("%s: system message missing from %q", p, sent)
		}
		if p == Antigravity {
			b, err := os.ReadFile(filepath.Join(r.Tmp, ".gemini/config/hooks.json"))
			if err != nil || !json.Valid(b) || !strings.Contains(string(b), "PreToolUse") {
				t.Fatal(string(b), err)
			}
		} else if !strings.Contains(args, "--disallowed-tools") {
			t.Fatal(args)
		}
		for _, line := range []string{
			`{"status":"SUCCESS","response":"Hi","usage":{"input_tokens":12,"cache_read_tokens":8,"output_tokens":4}}`,
			`{"type":"result","text":"Hi","result":"Hi","usage":{"input_tokens":4,"cache_read_input_tokens":8,"output_tokens":4}}`,
		} {
			ev := parse([]byte(line))
			if len(ev) != 1 || ev[0].Delta != "Hi" || !ev[0].Done || ev[0].InputTokens != 12 || ev[0].CachedTokens != 8 || ev[0].OutputTokens != 4 {
				t.Fatal(ev)
			}
		}
		// Grok 2 spreads its result over several lines.
		var got []core.HeadlessEvent
		for _, line := range strings.Split("a notice\n{\n  \"text\": \"Hi {\",\n  \"usage\": {\n    \"input_tokens\": 7\n  },\n  \"type\": \"result\",\n  \"result\": \"Hi {\"\n}\n", "\n") {
			got = append(got, parse([]byte(line))...)
		}
		if len(got) != 1 || got[0].Delta != "Hi {" || !got[0].Done || got[0].InputTokens != 7 {
			t.Fatalf("%s: result over several lines: %+v", p, got)
		}
		if ev := parse([]byte(`{"type":"error","message":"usage limit reached"}`)); len(ev) != 1 || !ev[0].Limited {
			t.Fatal(ev)
		}
	}
}

// agy ignores the saved login unless this marker sits beside its data folder.
func TestAntigravityPrivateHomeKeepsLogin(t *testing.T) {
	isolate(t)
	t.Setenv("SR_ANTIGRAVITY_BIN", "/usr/bin/true")
	for _, a := range []core.Account{
		{Provider: "antigravity", Name: "default", Native: true},
		{Provider: "antigravity", Name: "work", Home: t.TempDir()},
	} {
		marker := filepath.Join(filepath.Dir(Antigravity.data(a)), "antigravity-unified-session")
		if err := os.MkdirAll(filepath.Dir(marker), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(marker, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		interactive, err := Antigravity.Interactive(a, &core.Session{EventFile: filepath.Join(t.TempDir(), "s.events")}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer interactive.Cleanup()
		headless, _, err := Antigravity.Headless(a, core.HeadlessRequest{Prompt: "Hello", Tmp: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		for mode, l := range map[string]core.Launch{"interactive": interactive, "headless": headless} {
			home := ""
			for _, s := range l.Set {
				if v, ok := strings.CutPrefix(s, "HOME="); ok {
					home = v
				}
			}
			if got, err := os.Readlink(filepath.Join(home, ".gemini", "antigravity-unified-session")); err != nil || got != marker {
				t.Errorf("%s %s: marker link %q, %v", a.Name, mode, got, err)
			}
		}
	}
}
