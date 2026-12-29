package supervisor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sr/internal/core"
	"sr/internal/fake"
	"sr/internal/store"
)

func setup(t *testing.T, script string) (*store.Store, core.Provider, string) {
	t.Helper()
	t.Setenv("SR_HOME", t.TempDir())
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("OUT", out)
	p := fake.Provider{Script: script}
	core.Register(p)
	st, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"a", "b"} {
		if _, err := st.AddAccount(core.Account{Provider: "fake", Name: n}); err != nil {
			t.Fatal(err)
		}
	}
	return st, p, out
}

// The first launch reports its session id and then hits the limit; sr must
// stop it and resume the same session under the other account.
const switchScript = `
if [ -n "$RESUME_ID" ]; then
  echo "$SR_ACCOUNT resumed $RESUME_ID in $RESUME_MODE: $RESUME_PROMPT" >> "$OUT"; exit 7
fi
echo "$SR_ACCOUNT started" >> "$OUT"
echo '{"session":"S1","transcript":"/history/S1.jsonl","mode":"yolo"}' >> "$SR_EVENT_FILE"
echo '{"session":"S1","transcript":"/history/S1.jsonl"}' >> "$SR_EVENT_FILE"
echo '{"limit":true}' >> "$SR_EVENT_FILE"
sleep 30`

func TestSwitchesAccountOnLimit(t *testing.T) {
	st, p, out := setup(t, switchScript)
	start := time.Now()
	code, err := Run(st, p, nil, Options{Account: "a", ContinuePrompt: "go on"})
	if err != nil || code != 7 {
		t.Fatalf("code=%d err=%v, want the resumed agent's exit code 7", code, err)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("first launch was not stopped promptly")
	}
	b, _ := os.ReadFile(out)
	got := string(b)
	if !strings.HasPrefix(got, "a started\nb resumed S1 in yolo: ") || !strings.HasSuffix(got, "\n\ngo on\n") {
		t.Fatalf("got %q", got)
	}
	// The prompt alone must be enough to find the earlier conversation.
	for _, want := range []string{"session S1", "/history/S1.jsonl"} {
		if !strings.Contains(got, want) {
			t.Fatalf("prompt does not mention %q: %q", want, got)
		}
	}
	if u := st.Usage("fake", "a"); !u.LimitedUntil.After(time.Now()) {
		t.Fatal("account a was not marked limited")
	}
	if left, _ := filepath.Glob(filepath.Join(st.SessionsDir(), "*")); len(left) != 0 {
		t.Fatalf("event files left behind: %v", left)
	}
}

func TestNoSwitchKeepsRunning(t *testing.T) {
	script := strings.Replace(switchScript, "sleep 30", "sleep 1; exit 3", 1)
	st, p, out := setup(t, script)
	code, err := Run(st, p, nil, Options{Account: "a", NoSwitch: true})
	if err != nil || code != 3 {
		t.Fatalf("code=%d err=%v, want 3", code, err)
	}
	if b, _ := os.ReadFile(out); string(b) != "a started\n" {
		t.Fatalf("got %q", b)
	}
}

// With every other account limited there is nowhere to go: the session
// keeps running under the current account.
func TestStaysWhenNoAccountHasHeadroom(t *testing.T) {
	script := strings.Replace(switchScript, "sleep 30", "sleep 1; exit 4", 1)
	st, p, out := setup(t, script)
	for _, n := range []string{"b", "default"} {
		st.UpdateUsage("fake", n, func(u *core.Usage) { u.LimitedUntil = time.Now().Add(time.Hour) })
	}
	code, err := Run(st, p, nil, Options{Account: "a"})
	if err != nil || code != 4 {
		t.Fatalf("code=%d err=%v, want 4", code, err)
	}
	if b, _ := os.ReadFile(out); string(b) != "a started\n" {
		t.Fatalf("got %q", b)
	}
}

func TestHandoffPromptWithoutTranscript(t *testing.T) {
	got := handoffPrompt("grok", &core.Session{AgentSessionID: "S1"}, "go on")
	if !strings.Contains(got, "grok session S1") || strings.Contains(got, "JSONL") || !strings.HasSuffix(got, "\n\ngo on") {
		t.Fatalf("got %q", got)
	}
}
