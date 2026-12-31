package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sr/internal/core"
)

// One-shot commands never report usage back, so an old snapshot has to be
// refreshed before it is trusted, or every run lands on the same full login.
func TestOneShotRunRefreshesOldUsage(t *testing.T) {
	st := statusStore(t)
	if _, err := st.AddAccount(core.Account{Provider: "codex", Name: "work"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NATIVE_CODEX", os.Getenv("CODEX_HOME"))
	// default looked nearly unused days ago and is now full; work has
	// never been read.
	if err := st.UpdateUsage("codex", "default", func(u *core.Usage) {
		u.Windows = []core.Window{{Name: "7d", UsedPercent: 2, ResetsAt: time.Now().Add(72 * time.Hour)}}
		u.UpdatedAt = time.Now().Add(-96 * time.Hour)
	}); err != nil {
		t.Fatal(err)
	}
	stubCLI(t, "codex", `
case "$CODEX_HOME" in "$NATIVE_CODEX") name=default pct=100 ;; *) name=work pct=0 ;; esac
case "$*" in
  *app-server)
    echo "$name" >> "$SR_HOME/lookups"
    read -r init
    echo '{"id":1,"result":{}}'
    read -r ready
    read -r query
    echo '{"id":2,"result":{"rateLimits":{"primary":{"usedPercent":'$pct',"windowDurationMins":10080,"resetsAt":4082112000}}}}'
    ;;
  *) echo "$name" >> "$SR_HOME/runs" ;;
esac
`)
	p, _ := core.Lookup("codex")
	read := func(name string) string {
		b, _ := os.ReadFile(filepath.Join(st.Root, name))
		return strings.Join(strings.Fields(string(b)), " ")
	}
	if code, err := agent(st, p, []string{"exec", "hi"}); code != 0 || err != nil {
		t.Fatalf("exit %d: %v", code, err)
	}
	if got := read("runs"); got != "work" {
		t.Fatalf("ran under %q, want work", got)
	}
	// Runs in quick succession share a reading, and a named account needs none.
	before := read("lookups")
	if _, err := agent(st, p, []string{"exec", "hi"}); err != nil {
		t.Fatal(err)
	}
	if _, err := agent(st, p, []string{"--sr-account=default", "exec", "hi"}); err != nil {
		t.Fatal(err)
	}
	if got := read("runs"); got != "work work default" {
		t.Fatalf("ran under %q", got)
	}
	if after := read("lookups"); after != before {
		t.Fatalf("queried again: %q, then %q", before, after)
	}
}
