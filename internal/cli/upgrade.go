package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"sr/internal/core"
	"sr/internal/store"
)

// loginToken stores a long-lived token read from in, replacing any earlier
// token of the same account.
func loginToken(st *store.Store, providerName, name string, in io.Reader) error {
	p, err := provider(providerName)
	if err != nil {
		return err
	}
	tp, ok := p.(core.TokenLogin)
	if !ok {
		return fmt.Errorf("%s does not support --token", p.Name())
	}
	b, err := io.ReadAll(io.LimitReader(in, 64<<10))
	if err != nil {
		return err
	}
	token := strings.TrimSpace(string(b))
	if err := tp.CheckToken(token); err != nil {
		return err
	}
	acct, err := st.Account(p.Name(), name)
	if err != nil {
		if acct, err = st.AddAccount(core.Account{Provider: p.Name(), Name: name, AddedAt: time.Now()}); err != nil {
			return err
		}
	} else if !acct.Native && !tp.HasToken(acct) {
		return fmt.Errorf("%s is signed in without a token; run `sr remove %s %s` first", acct, p.Name(), name)
	}
	return tp.SaveToken(acct, token)
}

// upgrade runs each installed agent CLI's own updater, which knows how that
// CLI was installed.
func upgrade(args []string, out io.Writer) (int, error) {
	names := args
	if len(names) == 0 {
		names = core.ProviderNames()
	}
	var clis []core.Updater
	var labels []string
	for _, name := range names {
		p, err := provider(name)
		if err != nil {
			return 2, err
		}
		u, ok := p.(core.Updater)
		if !ok {
			continue
		}
		if _, err := exec.LookPath(u.Executable()); err != nil {
			if len(args) > 0 {
				return 1, fmt.Errorf("%s is not installed (%q is not on PATH)", p.Name(), u.Executable())
			}
			continue
		}
		clis, labels = append(clis, u), append(labels, p.Name())
	}
	if len(clis) == 0 {
		return 1, errors.New("no agent CLIs are installed")
	}
	var failed []string
	for i, u := range clis {
		before := version(u)
		fmt.Fprintf(out, "%s: checking for updates\n", labels[i])
		code, err := passthrough(core.Launch{Bin: u.Executable(), Args: u.UpdateArgs()})
		if err != nil || code != 0 {
			fmt.Fprintf(out, "%s: update failed (exit %d)\n", labels[i], code)
			failed = append(failed, labels[i])
			continue
		}
		if after := version(u); after != before {
			fmt.Fprintf(out, "%s: %s -> %s\n", labels[i], before, after)
		} else {
			fmt.Fprintf(out, "%s: %s, unchanged\n", labels[i], after)
		}
	}
	if len(failed) > 0 {
		return 1, fmt.Errorf("could not update %s", strings.Join(failed, ", "))
	}
	return 0, nil
}

func version(u core.Updater) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, u.Executable(), "--version").Output()
	line, _, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
	if err != nil || line == "" {
		return "unknown version"
	}
	return line
}
