package agents

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"sr/internal/cli"
	"sr/internal/core"
)

// Run the real supervisor and _hook command against a local stand-in for
// each terminal program. The stand-in executes the generated hook command.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "_hook" {
		os.Exit(cli.Main(os.Args[1:]))
	}
	if os.Getenv("SR_TEST_DRIVER") == "1" {
		os.Unsetenv("SR_TEST_DRIVER")
		os.Setenv("SR_TEST_AGENT", os.Args[1])
		if os.Args[1] == "agy" {
			os.Setenv("SR_TEST_AGENT", "antigravity")
		}
		os.Exit(cli.Main(os.Args[1:]))
	}
	if kind := os.Getenv("SR_TEST_AGENT"); kind != "" {
		if err := simulate(Provider(kind), os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func simulate(p Provider, args []string) error {
	if slices.Equal(args, []string{"usage", "--json"}) {
		if p == Grok {
			fmt.Println(`{"status":"ok","usedPercent":5,"period":"weekly"}`)
		} else {
			fmt.Println(`{"status":"SUCCESS","command":{"data":{"groups":[{"buckets":[{"id":"gemini-weekly","remaining_fraction":1}]}]}}}`)
		}
		return nil
	}
	if os.Getenv("SR_ACCOUNT") == "work" {
		want := []string{"--resume", "S1", "--fork-session", "--model", "chosen", "--"}
		if p == Antigravity {
			if os.Getenv("ANTIGRAVITY_CREDENTIAL_SCOPE") == "" {
				return fmt.Errorf("no private scope")
			}
			want = []string{"--no-server", "--conversation", "S1", "--model", "chosen", "-i"}
		} else if !strings.HasSuffix(os.Getenv("GROK_HOME"), "/accounts/grok/work") {
			return fmt.Errorf("wrong Grok home")
		}
		last := len(args) - 1
		if last < 0 || !slices.Equal(args[:last], want) || !strings.Contains(args[last], "session S1") ||
			!strings.HasSuffix(args[last], "carry on") {
			return fmt.Errorf("unexpected handoff: %q", args)
		}
		fmt.Println("continued with work")
		return nil
	}
	type action struct{ Command string }
	var cmd, body string
	if p == Grok {
		files, err := filepath.Glob(filepath.Join(os.Getenv("GROK_HOME"), "hooks", "sr-*.json"))
		if err != nil || len(files) != 1 {
			return fmt.Errorf("hook files: %v", files)
		}
		b, err := os.ReadFile(files[0])
		if err != nil {
			return err
		}
		var config struct {
			Hooks map[string][]struct{ Hooks []action }
		}
		if err = json.Unmarshal(b, &config); err != nil {
			return err
		}
		cmd = config.Hooks["StopFailure"][0].Hooks[0].Command
		body = `{"hookEventName":"stop_failure","sessionId":"S1","error":"rate_limit"}`
	} else {
		b, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".gemini/config/hooks.json"))
		if err != nil {
			return err
		}
		var config map[string]map[string][]action
		if err = json.Unmarshal(b, &config); err != nil {
			return err
		}
		if len(config["existing"]) == 0 {
			return fmt.Errorf("existing hook lost")
		}
		cmd = config["sr-session"]["Stop"][0].Command
		body = `{"hookEventName":"Stop","conversationId":"S1","terminationReason":"ERROR","error":"quota exceeded"}`
	}
	hook := exec.Command("sh", "-c", cmd)
	hook.Stdin = strings.NewReader(body)
	if b, err := hook.CombinedOutput(); err != nil {
		return fmt.Errorf("%v %s", err, b)
	}
	time.Sleep(7 * time.Second)
	return fmt.Errorf("failed to switch")
}

func TestHandoff(t *testing.T) {
	for _, p := range []Provider{Antigravity, Grok} {
		t.Run(p.Name(), func(t *testing.T) {
			st := isolate(t)
			t.Setenv("GORACE", "atexit_sleep_ms=0")
			t.Setenv("SR_CONTINUE_PROMPT", "carry on")
			t.Setenv("SR_EVENT_FILE", "")
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("SR_"+strings.ToUpper(p.Name())+"_BIN", exe)
			if _, err = st.AddAccount(core.Account{Provider: p.Name(), Name: "work"}); err != nil {
				t.Fatal(err)
			}
			hookPath := filepath.Join(os.Getenv("HOME"), ".gemini", "config", "hooks.json")
			if err = os.MkdirAll(filepath.Dir(hookPath), 0700); err != nil {
				t.Fatal(err)
			}
			const original = `{"existing":{"SessionStart":[]}}`
			if err = os.WriteFile(hookPath, []byte(original), 0600); err != nil {
				t.Fatal(err)
			}
			args := []string{p.Name(), "--sr-account=default", "--model", "chosen", "--resume", "old"}
			if p == Antigravity {
				args[0] = "agy"
				args = append(args, "-i", "original")
			} else {
				args = append(args, "--", "original")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, exe, args...)
			cmd.Env = append(os.Environ(), "SR_TEST_DRIVER=1")
			output, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(output), "continued with work") {
				t.Fatalf("switch failed: %v %s", err, output)
			}
			if !st.Usage(p.Name(), "default").ForGroup(p.QuotaGroup(args)).LimitedUntil.After(time.Now()) {
				t.Fatal("exhausted login not benched")
			}
			if left, _ := os.ReadDir(st.SessionsDir()); len(left) != 0 {
				t.Fatal("session files left behind", left)
			}
			if left, _ := os.ReadDir(filepath.Join(p.native(), "hooks")); len(left) != 0 {
				t.Fatal("hooks left behind")
			}
			if b, _ := os.ReadFile(hookPath); string(b) != original {
				t.Fatal("changed native hooks")
			}
		})
	}
}
