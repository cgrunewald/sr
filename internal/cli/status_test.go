package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "sr/internal/codex"
	"sr/internal/core"
	"sr/internal/pool"
	"sr/internal/store"
)

func statusStore(t *testing.T) *store.Store {
	t.Helper()
	t.Setenv("SR_HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("SR_CODEX_BASE_HOME", t.TempDir())
	// Don't discover CLIs that happen to be installed on this machine.
	t.Setenv("SR_ANTIGRAVITY_BIN", "/missing/agy")
	t.Setenv("SR_GROK_BIN", "/missing/grok")
	st, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Accounts(); err != nil {
		t.Fatal(err)
	}
	return st
}

func stubCLI(t *testing.T, provider, script string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), provider)
	if err := os.WriteFile(path, []byte("#!/bin/sh\nset -eu\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SR_"+strings.ToUpper(provider)+"_BIN", path)
}

func TestStatusRefreshesEachLoginAndCachesResults(t *testing.T) {
	st := statusStore(t)
	for _, p := range []string{"claude", "codex"} {
		if _, err := st.AddAccount(core.Account{Provider: p, Name: "work"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.UpdateUsage("claude", "work", func(u *core.Usage) {
		u.LimitedUntil = time.Now().Add(time.Hour)
	}); err != nil {
		t.Fatal(err)
	}
	// A running Codex session may have a non-default profile linked in.
	link := filepath.Join(st.AccountHome("codex", "work"), "config.toml")
	target := filepath.Join(t.TempDir(), "config.toml")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NATIVE_CLAUDE", os.Getenv("CLAUDE_CONFIG_DIR"))
	t.Setenv("NATIVE_CODEX", os.Getenv("CODEX_HOME"))
	t.Setenv("ANTHROPIC_API_KEY", "override")
	stubCLI(t, "claude", `
IFS= read -r query
case "$query" in *get_usage*skip_behaviors*true*) ;; *) exit 1;; esac
test -z "${ANTHROPIC_API_KEY-}"
test "$CLAUDE_CONFIG_DIR" != "$NATIVE_CLAUDE"
test "$CLAUDE_CONFIG_DIR" != "$CLAUDE_SECURESTORAGE_CONFIG_DIR"
case "$CLAUDE_SECURESTORAGE_CONFIG_DIR" in
  "$NATIVE_CLAUDE") pct=100 ;;
  "$SR_HOME/accounts/claude/work") pct=0 ;;
  *) exit 1 ;;
esac
echo "$CLAUDE_CONFIG_DIR" >> "$SR_HOME/lookups"
echo '{"type":"system"}'
echo '{"type":"control_response","response":{"request_id":"usage","subtype":"success","response":{"subscription_type":"max","rate_limits":{"five_hour":null,"seven_day":{"utilization":'$pct',"resets_at":"2099-05-10T16:00:00+00:00"}}}}}'
`)
	stubCLI(t, "codex", `
case "$*" in *app-server) ;; *) exit 1;; esac
case "$CODEX_HOME" in
  "$NATIVE_CODEX") pct=15 ;;
  "$SR_HOME/accounts/codex/work") pct=34 ;;
  *) exit 1 ;;
esac
IFS= read -r init
case "$init" in *initialize*) ;; *) exit 1;; esac
echo '{"id":1,"result":{}}'
IFS= read -r ready
IFS= read -r query
case "$ready $query" in *initialized*account/rateLimits/read*) ;; *) exit 1;; esac
echo '{"method":"account/updated","params":{}}'
echo '{"id":2,"result":{"rateLimits":{"planType":"pro","primary":{"usedPercent":'$pct',"windowDurationMins":300,"resetsAt":4082112000},"secondary":{"usedPercent":8.5,"windowDurationMins":10080}}}}'
`)
	var out, warnings bytes.Buffer
	runStatus := func(args ...string) string {
		t.Helper()
		out.Reset()
		warnings.Reset()
		if err := status(st, args, &out, &warnings); err != nil {
			t.Fatal(err)
		}
		if warnings.Len() != 0 {
			t.Fatal(warnings.String())
		}
		return out.String()
	}
	table := runStatus()
	if !strings.Contains(table, "7d 0%") || !strings.Contains(table, "just now") {
		t.Fatal(table)
	}
	first := st.Usage("claude", "work")
	if first.UpdatedAt.IsZero() || !first.LimitedUntil.IsZero() {
		t.Fatalf("previously limited account not refreshed: %+v", first)
	}
	fresh := runStatus("--json")
	var rows []pool.AccountStatus
	if err := json.Unmarshal([]byte(fresh), &rows); err != nil || len(rows) != 4 {
		t.Fatalf("status JSON: %v %s", err, fresh)
	}
	if rows[0].Available || rows[0].AvailableAt.Year() != 2099 || !rows[1].Available || rows[1].Plan != "max" ||
		rows[2].Plan != "pro" || len(rows[2].Windows) != 2 || rows[2].Windows[0].Name != "5h" ||
		rows[2].Windows[1].UsedPercent != 8.5 || rows[2].Windows[0].ResetsAt.Unix() != 4082112000 {
		t.Fatal(fresh)
	}
	for i, want := range []float64{100, 0, 15, 34} {
		if rows[i].UsageUpdated == nil || len(rows[i].Windows) == 0 || rows[i].Windows[0].UsedPercent != want {
			t.Fatalf("row %d: %+v", i, rows[i])
		}
	}
	if got, err := os.Readlink(link); err != nil || got != target {
		t.Fatalf("profile link changed: %q %v", got, err)
	}
	if cached := runStatus("--cached", "--json"); cached != fresh {
		t.Fatalf("cached result changed: %s", cached)
	}
	paths, err := os.ReadFile(filepath.Join(st.Root, "lookups"))
	dirs := strings.Fields(string(paths))
	if err != nil || len(dirs) != 4 || len(core.Set(dirs...)) != 4 {
		t.Fatalf("expected a private config for each live lookup: %q %v", paths, err)
	}
	for _, dir := range dirs {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("temporary directory left behind: %s", dir)
		}
	}
	// An immediate launch should use the fresh results without triggering
	// another round of quota requests.
	p, _ := core.Lookup("claude")
	if got, err := pool.PickInteractive(st, p, core.Profile{}, nil); err != nil || got.Name != "work" {
		t.Fatalf("selected %s, want work: %v", got, err)
	}
	if after, err := os.ReadFile(filepath.Join(st.Root, "lookups")); err != nil || !bytes.Equal(after, paths) {
		t.Fatalf("queried again after status: %s, %v", after, err)
	}
	// Simulate an old snapshot that favors the exhausted login. An automatic
	// launch must refresh first, even when resuming an existing session.
	if err := st.SetWindows("claude", "default", core.Usage{Windows: []core.Window{{Name: "7d", UsedPercent: 0}}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetWindows("claude", "work", core.Usage{Windows: []core.Window{{Name: "7d", UsedPercent: 100, ResetsAt: time.Now().Add(time.Hour)}}}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"default", "work"} {
		if err := st.UpdateUsage("claude", name, func(u *core.Usage) { u.UpdatedAt = time.Now().Add(-10 * time.Minute) }); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := pool.PickInteractive(st, p, core.Profile{}, nil); err != nil || got.Name != "work" {
		t.Fatalf("selected %s, want work: %v", got, err)
	}
}

func TestStatusFallsBackWithoutChangingCache(t *testing.T) {
	st := statusStore(t)
	if err := st.SetWindows("claude", "default", core.Usage{Windows: []core.Window{{Name: "5h", UsedPercent: 42}}}); err != nil {
		t.Fatal(err)
	}
	old := st.Usage("claude", "default")
	stubCLI(t, "claude", `read -r query
echo '{"type":"control_response","response":{"request_id":"usage","subtype":"success","response":{"rate_limits":null}}}'`)
	stubCLI(t, "codex", `read -r query
echo '{"id":1,"error":{"code":-1,"message":"private details"}}'`)
	var out, warnings bytes.Buffer
	if err := status(st, []string{"--json"}, &out, &warnings); err != nil {
		t.Fatal(err)
	}
	if !json.Valid(out.Bytes()) || !strings.Contains(out.String(), `"used_percent": 42`) ||
		!st.Usage("claude", "default").UpdatedAt.Equal(old.UpdatedAt) {
		t.Fatalf("lost or relabeled cached usage: %s", out.String())
	}
	if !strings.Contains(warnings.String(), "claude/default") || !strings.Contains(warnings.String(), "codex/default") ||
		!strings.Contains(warnings.String(), "using saved reading from "+old.UpdatedAt.Local().Format("2006-01-02 15:04 MST")) ||
		!strings.Contains(warnings.String(), "no saved reading") || strings.Contains(warnings.String(), "private details") {
		t.Fatalf("unexpected warning: %s", warnings.String())
	}
}

func TestRefreshTimesOutWithoutLosingOtherResults(t *testing.T) {
	st := statusStore(t)
	stubCLI(t, "claude", `read -r query
echo '{"type":"control_response","response":{"request_id":"usage","subtype":"success","response":{"rate_limits":{"five_hour":{"utilization":0.5,"resets_at":null}}}}}'`)
	stubCLI(t, "codex", "exec sleep 30")
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if err := pool.RefreshUsage(ctx, st); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected timeout, got %v", err)
	}
	if got := st.Usage("claude", "default").Windows; len(got) != 1 || got[0].UsedPercent != 0.5 {
		t.Fatalf("successful account not updated: %+v", got)
	}
}

// The event file must carry what a handoff needs and nothing the user typed.
func TestHookKeepsOnlySessionFields(t *testing.T) {
	dir := t.TempDir()
	in, events := filepath.Join(dir, "in"), filepath.Join(dir, "events")
	os.WriteFile(in, []byte(`{"hook_event_name":"SessionStart","session_id":"S","transcript_path":"/h/S.jsonl","permission_mode":"plan","prompt":"private"}`), 0o600)
	f, err := os.Open(in)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	stdin := os.Stdin
	os.Stdin = f
	defer func() { os.Stdin = stdin }()
	t.Setenv("SR_EVENT_FILE", events)
	if code := Main([]string{"_hook"}); code != 0 {
		t.Fatal(code)
	}
	b, _ := os.ReadFile(events)
	if want := `{"hook_event_name":"SessionStart","permission_mode":"plan","session_id":"S","transcript_path":"/h/S.jsonl"}` + "\n"; string(b) != want {
		t.Fatalf("got %s", b)
	}
}
