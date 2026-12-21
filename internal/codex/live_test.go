package codex

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"

	"sr/internal/core"
)

// TestLiveRollout runs the real codex CLI once (set SR_LIVE=1) and checks
// that Watch finds the session log it wrote and reads usage from it.
func TestLiveRollout(t *testing.T) {
	if os.Getenv("SR_LIVE") == "" {
		t.Skip("set SR_LIVE=1 to run against the real codex CLI")
	}
	dir := t.TempDir()
	s := &core.Session{Cwd: dir, Started: time.Now()}
	cmd := exec.Command("codex", "exec", "--skip-git-repo-check", "Reply with just: ok")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("codex exec: %v\n%s", err, out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	events := make(chan core.Event, 64)
	go Provider{}.Watch(ctx, core.Account{Native: true}, s, events)
	var id string
	var usage *core.Usage
	for id == "" || usage == nil {
		select {
		case ev := <-events:
			switch ev.Kind {
			case core.EventSession:
				id = ev.SessionID
			case core.EventUsage:
				usage = ev.Usage
			case core.EventLimit:
				t.Fatalf("unexpected limit event: %s", ev.Detail)
			}
		case <-ctx.Done():
			t.Fatalf("timed out: session id %q, usage %+v", id, usage)
		}
	}
	t.Logf("session %s usage %+v", id, *usage)
	if len(usage.Windows) == 0 {
		t.Fatal("no usage windows parsed")
	}
}
