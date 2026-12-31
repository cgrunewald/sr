package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	_ "sr/internal/agents"
	"sr/internal/core"
)

func TestComplete(t *testing.T) {
	st := statusStore(t)
	for _, a := range []core.Account{{Provider: "antigravity", Name: "work"}, {Provider: "claude", Name: "home"}} {
		if _, err := st.AddAccount(a); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.NewProfileDir("claude", "lean"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ line, want string }{
		{"lo", "login"},
		{"ag", "agy"},
		{"login gr", "grok"},
		{"login agy w", "work"},
		{"login claude home ", "--token"},
		{"login codex home ", ""},
		{"remove claude h", "home"},
		{"status --json ", "--cached"},
		{"upgrade claude c", "codex"},
		{"claude --sr-a", "--sr-account="},
		{"claude --sr-account=h", "--sr-account=home"},
		{"claude --sr-profile=", "--sr-profile=default --sr-profile=lean"},
		{"claude -- --sr-a", ":files"},
		{"claude ", ":files"},
		{"exec claude --sr-n", "--sr-no-switch"},
		{"exec claude -- ", ":command"},
		{"exec claude -- cat ", ":files"},
		{"profile remove claude ", "lean"},
		{"profile create claude new --from ", "default lean"},
		{"profile create claude new --from=x ", ""},
		{"serve --tls-cert ", ":files"},
		{"serve --addr ", ""},
		{"daemon p", "pair"},
		{"daemon install --t", "--tailscale --tls-cert --tls-key"},
		{"completion ", "bash fish zsh"},
		{"defaults cl", "claude"},
		{"defaults claude ", "-- --reset"},
		{"nonsense ", ""},
	} {
		var got []string
		for _, c := range complete(st, strings.Split(tc.line, " ")) {
			got = append(got, c.value)
		}
		if s := strings.Join(got, " "); s != tc.want {
			t.Errorf("sr %s: got %q, want %q", tc.line, s, tc.want)
		}
	}
}

func TestCompletionScripts(t *testing.T) {
	for _, shell := range []string{"bash", "fish", "zsh"} {
		var out bytes.Buffer
		if code, err := completion([]string{shell}, &out); code != 0 || err != nil {
			t.Fatal(shell, code, err)
		}
		bin, err := exec.LookPath(shell)
		if err != nil {
			continue
		}
		file := filepath.Join(t.TempDir(), "sr")
		if err := os.WriteFile(file, out.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		if b, err := exec.Command(bin, "-n", file).CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", shell, err, b)
		}
	}
	if code, err := completion([]string{"tcsh"}, &bytes.Buffer{}); code != 2 || err == nil {
		t.Error("accepted an unsupported shell")
	}
}
