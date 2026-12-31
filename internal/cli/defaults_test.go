package cli

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"sr/internal/core"
)

func TestDefaults(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("Claude's default differs as root")
	}
	st := statusStore(t)
	const skip = "--allow-dangerously-skip-permissions"
	check := func(provider, args, want string) {
		t.Helper()
		p, _ := core.Lookup(provider)
		got, err := withDefaults(st, p, strings.Fields(args))
		if s := strings.Join(got, " "); err != nil || s != want {
			t.Errorf("sr %s %s: got %q %v, want %q", provider, args, s, err, want)
		}
	}
	set := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if code, err := defaults(st, args, &out); code != 0 || err != nil {
			t.Fatal(args, code, err)
		}
		return out.String()
	}

	check("claude", "", skip)
	check("claude", "-p hi", skip+" -p hi")
	check("claude", skip+" hi", skip+" hi")
	check("claude", "--restricted", "--restricted")
	check("claude", "mcp list", "mcp list")
	check("claude", "--version", "--version")
	check("codex", "hi", "hi")

	set("claude", "--", skip, "--model", "opus", "--add-dir=/a")
	check("claude", "hi", skip+" --model opus --add-dir=/a hi")
	check("claude", "--model=haiku --add-dir=/b", skip+" --add-dir=/a --model=haiku --add-dir=/b")
	check("claude", "-- --model", skip+" --model opus --add-dir=/a -- --model")

	set("codex", "--", "--model", "gpt", "-c", "a=1")
	check("codex", "resume ID", "resume --model gpt -c a=1 ID")
	check("codex", "-m other -c b=2", "-c a=1 -m other -c b=2")
	check("codex", "exec hi", "exec hi")

	if out := set("claude", "--"); !strings.Contains(out, "(none)") {
		t.Error(out)
	}
	check("claude", "hi", "hi")
	set("claude", "--reset")
	check("claude", "hi", skip+" hi")
	if out := set(); !strings.Contains(out, skip) || !strings.Contains(out, "--model gpt -c a=1") {
		t.Error(out)
	}

	for _, bad := range [][]string{{"nope"}, {"claude", "--model"}, {"claude", "--", "prompt"}, {"claude", "--", "-p"},
		{"claude", "--", "--sr-no-switch"}, {"claude", "--", "--verbose", "--", "x"}} {
		if code, err := defaults(st, bad, &bytes.Buffer{}); code != 2 || err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
