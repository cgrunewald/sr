package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sr/internal/claude"
	"sr/internal/core"
)

const testToken = "sk-ant-oat01-test"

func TestTokenLogin(t *testing.T) {
	st := statusStore(t)
	for _, bad := range []string{"", "sk-ant-api03-key", "sk-ant-oat01-a b"} {
		if err := loginToken(st, "claude", "vm", strings.NewReader(bad)); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	if _, err := st.Account("claude", "vm"); err == nil {
		t.Fatal("a rejected token must not create an account")
	}
	if err := loginToken(st, "codex", "vm", strings.NewReader(testToken)); err == nil {
		t.Fatal("codex has no token login")
	}
	if err := loginToken(st, "claude", "default", strings.NewReader(testToken)); err == nil {
		t.Fatal("the native login must not be replaced")
	}
	for i := 0; i < 2; i++ { // storing again rotates the token
		if err := loginToken(st, "claude", "vm", strings.NewReader(testToken+"\n")); err != nil {
			t.Fatal(err)
		}
	}
	a, err := st.Account("claude", "vm")
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK",
		"CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"} {
		t.Setenv(k, "1")
	}
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "other")
	l, err := claude.Provider{}.Base(a, core.Profile{})
	if err != nil {
		t.Fatal(err)
	}
	var tokens int
	for _, kv := range l.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		switch {
		case k == "CLAUDE_CODE_OAUTH_TOKEN":
			tokens++
			if v != testToken {
				t.Fatalf("token %q", v)
			}
		case strings.HasPrefix(k, "ANTHROPIC_A"), strings.HasPrefix(k, "CLAUDE_CODE_USE_"):
			t.Fatalf("%s would override the subscription", k)
		}
	}
	if tokens != 1 {
		t.Fatalf("%d tokens in environment", tokens)
	}
	files, _ := filepath.Glob(filepath.Join(a.Home, "*token*"))
	if len(files) != 1 {
		t.Fatalf("token files %v", files)
	}
	if fi, _ := os.Stat(files[0]); fi.Mode().Perm() != 0o600 {
		t.Fatalf("token mode %v", fi.Mode())
	}

	// Removing it must not run a sign-out, which could revoke the login elsewhere.
	marker := filepath.Join(t.TempDir(), "ran")
	t.Setenv("MARKER", marker)
	stubCLI(t, "claude", `touch "$MARKER"`)
	if code, err := remove(st, []string{"claude", "vm"}); code != 0 || err != nil {
		t.Fatal(code, err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("ran sign-out for a token account")
	}
	if _, err := os.Stat(a.Home); !os.IsNotExist(err) {
		t.Fatal("token left behind")
	}
}

func TestUpgrade(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	t.Setenv("LOG", log)
	t.Setenv("PATH", "/usr/bin:/bin") // hide any real optional CLIs
	stubCLI(t, "claude", `
if [ "$1" = --version ]; then if [ -e "$LOG" ]; then echo 2.0; else echo 1.0; fi; exit; fi
echo "claude $*" >> "$LOG"`)
	stubCLI(t, "codex", `
[ "$1" = --version ] && { echo 5; exit; }
echo "codex $*" >> "$LOG"; exit 3`)
	t.Setenv("SR_GROK_BIN", "/nonexistent/grok")
	t.Setenv("SR_AGY_BIN", "/nonexistent/agy")

	var out bytes.Buffer
	if code, err := upgrade([]string{"claude"}, &out); code != 0 || err != nil {
		t.Fatal(code, err)
	}
	if !strings.Contains(out.String(), "claude: 1.0 -> 2.0") {
		t.Fatalf("output %q", out.String())
	}
	os.Remove(log)
	out.Reset()
	// One failure does not stop the others, but is reported.
	if code, _ := upgrade(nil, &out); code != 1 {
		t.Fatalf("code %d: %s", code, out.String())
	}
	b, _ := os.ReadFile(log)
	if string(b) != "claude update\ncodex update\n" {
		t.Fatalf("ran %q", b)
	}
	if code, err := upgrade([]string{"grok"}, &out); code == 0 || err == nil {
		t.Fatal("naming a missing CLI must fail")
	}
	if code, err := upgrade([]string{"nope"}, &out); code == 0 || err == nil {
		t.Fatal("unknown provider accepted")
	}
}
