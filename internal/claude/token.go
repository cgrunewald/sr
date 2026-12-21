package claude

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"sr/internal/core"
)

// A token account holds a long-lived subscription token made by
// `claude setup-token`, for machines where a browser sign-in is impractical.
func tokenPath(a core.Account) string { return filepath.Join(a.Home, "oauth-token") }

func readToken(a core.Account) string {
	if a.Native || a.Home == "" {
		return ""
	}
	b, _ := os.ReadFile(tokenPath(a))
	return strings.TrimSpace(string(b))
}

func (Provider) HasToken(a core.Account) bool { return readToken(a) != "" }

// CheckToken refuses API keys, which would be billed per token instead of
// drawing on the subscription.
func (Provider) CheckToken(token string) error {
	if !strings.HasPrefix(token, "sk-ant-oat") || strings.ContainsAny(token, " \t\r\n") {
		return errors.New("not a subscription token; create one with `claude setup-token`")
	}
	return nil
}

func (p Provider) SaveToken(a core.Account, token string) error {
	if a.Native || a.Home == "" {
		return errors.New("a token needs a named account, not the CLI's own login")
	}
	if err := p.CheckToken(token); err != nil {
		return err
	}
	if err := os.MkdirAll(a.Home, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(a.Home, ".oauth-token-") // created 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(token + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), tokenPath(a))
}
