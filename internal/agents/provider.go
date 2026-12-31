// Package agents adapts the Antigravity and Grok Build terminal CLIs.
package agents

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"sr/internal/core"
)

type Provider string

const (
	Antigravity Provider = "antigravity"
	Grok        Provider = "grok"
)

func init() {
	core.Register(Antigravity)
	core.Register(Grok)
}

func (p Provider) Name() string { return string(p) }

func (p Provider) Executable() string {
	if b := os.Getenv("SR_" + strings.ToUpper(string(p)) + "_BIN"); b != "" {
		return b
	}
	if p == Antigravity {
		if b := os.Getenv("SR_AGY_BIN"); b != "" {
			return b
		}
		return "agy"
	}
	return "grok"
}

func (p Provider) Installed() bool { _, err := exec.LookPath(p.Executable()); return err == nil }

func (p Provider) LoginArgs() []string { return []string{"login"} }

func (p Provider) UpdateArgs() []string { return []string{"update"} }

func (p Provider) LogoutArgs() []string { return []string{"logout"} }

func (p Provider) ModelPrefixes() []string {
	if p == Antigravity {
		return []string{"gemini-"}
	}
	return []string{"grok-"}
}

func (p Provider) Models() []string {
	if !p.Installed() {
		return nil
	}
	return []string{"default"}
}

func (p Provider) ExclusiveProfile() bool { return true }

func (p Provider) settings() string {
	if p == Grok {
		return "config.toml"
	}
	return "settings.json"
}

func (p Provider) native() string {
	if p == Grok {
		if d := os.Getenv("GROK_HOME"); d != "" {
			return d
		}
		return filepath.Join(os.Getenv("HOME"), ".grok")
	}
	return filepath.Join(os.Getenv("HOME"), ".gemini", "antigravity-cli")
}

func (p Provider) data(a core.Account) string {
	if a.Native {
		return p.native()
	}
	if p == Grok {
		return a.Home
	}
	return filepath.Join(a.Home, ".gemini", "antigravity-cli")
}

func (p Provider) NewProfile(dir string, from *core.Profile) error {
	file := p.settings()
	if from != nil {
		src := from.Dir
		if from.IsDefault() {
			src = p.native()
		}
		if err := core.CopyTree(filepath.Join(src, file), filepath.Join(dir, file)); err != nil {
			return err
		}
	}
	dst := filepath.Join(dir, file)
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		return err
	}
	var data []byte
	if p == Antigravity {
		data = []byte("{}\n")
	}
	return os.WriteFile(dst, data, 0600)
}

// Only link conversation data. In particular, never copy or symlink login
// files, identity caches, leader sockets, or the entire native home.
func (p Provider) prepare(a core.Account, pr core.Profile) error {
	if a.Native {
		if !pr.IsDefault() {
			return fmt.Errorf("use a managed %s account with this profile", p)
		}
		return nil
	}
	dir := p.data(a)
	if filepath.Clean(dir) == filepath.Clean(p.native()) {
		return fmt.Errorf("managed %s account overlaps its native home", p)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	shared := []string{"sessions"}
	if p == Antigravity {
		shared = []string{"conversations", "brain", "media_cas", "conversation_summaries.db"}
	}
	for _, name := range shared {
		src, dst := filepath.Join(p.native(), name), filepath.Join(dir, name)
		if !strings.HasSuffix(name, ".db") {
			if err := os.MkdirAll(src, 0700); err != nil {
				return err
			}
		}
		if err := os.Symlink(src, dst); err != nil {
			if target, _ := os.Readlink(dst); target != src {
				return fmt.Errorf("cannot share %s: %w", name, err)
			}
		}
	}
	file := p.settings()
	target := filepath.Join(p.native(), file)
	if !pr.IsDefault() {
		target = filepath.Join(pr.Dir, file)
	}
	link := filepath.Join(dir, file)
	if old, err := os.Readlink(link); err == nil {
		if old == target {
			return nil
		}
		if err := os.Remove(link); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		if pr.IsDefault() {
			return nil
		}
		return fmt.Errorf("profile would replace existing %s", link)
	}
	if _, err := os.Stat(target); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	if err := os.Symlink(target, link); err != nil {
		if old, _ := os.Readlink(link); old != target {
			return err
		}
	}
	return nil
}

func (p Provider) environment(a core.Account) core.Launch {
	l := core.Launch{Bin: p.Executable()}
	if p == Grok {
		l.Unset = []string{"XAI_API_KEY", "GROK_API_KEY", "CURSOR_API_KEY", "GROK_LEADER_SOCKET"}
		return l.WithEnv("GROK_HOME=" + p.data(a))
	}
	l.Unset = []string{"GEMINI_API_KEY", "GOOGLE_API_KEY", "AGY_LLM_GATEWAY_API_KEY", "AGY_ACCOUNT", "AGY_ADC_AUTH"}
	if !a.Native {
		// The system keyring is independent of HOME. Ask for a scope per account
		// as well, though agy 1.6.7 on macOS ignores it.
		scope := fmt.Sprintf("sr-%x", sha256.Sum256([]byte(a.Home)))
		l = l.WithEnv("HOME="+a.Home, "ANTIGRAVITY_CREDENTIAL_SCOPE="+scope)
		if runtime.GOOS == "darwin" {
			l = l.WithEnv(fileTokens(p.data(a)))
		}
	}
	return l
}

func (p Provider) Base(a core.Account, pr core.Profile) (core.Launch, error) {
	if err := p.prepare(a, pr); err != nil {
		return core.Launch{}, err
	}
	return p.environment(a), nil
}

var subcommands = map[Provider][]string{
	Grok: strings.Fields(`about agent agent-host ah automations bedrock clone cloud completions dashboard
  doctor du environment export generate-rule rule help inspect leader login logout mcp memory models
  persist plugin sessions setup team trace update usage version v whoami worker worktree wrap`),
	Antigravity: strings.Fields(`acp agent agents agentview changelog conversations help install login logout
  mcp mic-serve models plugin plugins remote-control server update usage`),
}

func (p Provider) Supervised(args []string) bool {
	if len(args) > 0 && slices.Contains(subcommands[p], args[0]) {
		return false
	}
	for _, arg := range args {
		name, _, _ := strings.Cut(arg, "=")
		switch name {
		case "--":
			return true
		case "-p", "--print", "--prompt", "--single", "--prompt-file", "--prompt-json", "--version", "-v", "--help", "-h", "--server", "--hub", "--remote-agent":
			return false
		}
	}
	return true
}

func (p Provider) Watch(ctx context.Context, _ core.Account, s *core.Session, out chan<- core.Event) {
	core.TailLines(ctx, s.EventFile, false, func(line []byte) {
		for _, ev := range p.events(line) {
			select {
			case out <- ev:
			case <-ctx.Done():
				return
			}
		}
	})
}
