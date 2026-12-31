// Package cli implements the sr commands.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"sr/internal/claude"
	"sr/internal/core"
	"sr/internal/daemon"
	"sr/internal/pool"
	"sr/internal/server"
	"sr/internal/store"
	"sr/internal/supervisor"
)

const usage = `sr - run agent CLIs across several accounts

Usage:
  sr login <provider> <name>      sign in to another account
  sr login claude <name> --token  store a token from "claude setup-token",
                                  read from stdin
  sr upgrade [provider...]        update the installed agent CLIs
  sr status [--json] [--cached]   refresh and show usage, or read saved usage
  sr remove <provider> <name>     sign out of and forget an account
  sr profile list                 list configuration profiles
  sr profile create <provider> <name> [--from <profile>|default]
                                  new profile: blank, or a copy of another
  sr profile path <provider> <name>
  sr profile remove <provider> <name>
  sr defaults [provider]          show the options passed on every run
  sr defaults <provider> -- options...
                                  replace them (nothing after "--" for none)
  sr defaults <provider> --reset  go back to sr's own
  sr <provider> [args...]         run the agent with an account that has
                                  headroom; interactive sessions move to
                                  another account when the limit is hit
  sr exec <provider> -- cmd...    run any command with an account's environment
  sr serve [--addr host:port] [--key-file f] [--tls-cert f --tls-key f]
                                  OpenAI-compatible chat completions API
  sr daemon install [--addr host:port] [--tailscale] [--tls-cert f --tls-key f]
                                  run the API as a background service
  sr daemon pair                  QR code and link to connect an app
  sr daemon status | key | uninstall
  sr completion <shell>           print tab completions for bash, fish or zsh

Options for "sr <provider>" and "sr exec" (anywhere before "--"):
  --sr-account=<name>             use this account instead of picking one
  --sr-profile=<name>             run with this configuration profile
  --sr-no-switch                  never switch accounts mid-session

Providers: %s
Antigravity also accepts the alias agy.
`

// Main runs sr and returns the process exit code.
func Main(args []string) int {
	code, err := run(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sr:", err)
		if code == 0 {
			code = 1
		}
	}
	return code
}

func run(args []string) (int, error) {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Printf(usage, strings.Join(core.ProviderNames(), ", "))
		return 0, nil
	}
	if args[0] == "_hook" {
		return 0, hook()
	}
	// Package builds run this, so it must not touch the account store.
	if args[0] == "completion" || args[0] == "completions" {
		return completion(args[1:], os.Stdout)
	}
	st, err := store.Open()
	if err != nil {
		return 1, err
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "login":
		return login(st, rest)
	case "upgrade", "update":
		return upgrade(rest, os.Stdout)
	case "status", "accounts", "ls":
		return 0, status(st, rest, os.Stdout, os.Stderr)
	case "remove", "rm", "logout":
		return remove(st, rest)
	case "profile", "profiles":
		return profile(st, rest)
	case "defaults":
		return defaults(st, rest, os.Stdout)
	case "exec":
		return execCmd(st, rest)
	case "serve":
		return 0, serve(st, rest)
	case "daemon":
		return daemonCmd(st, rest)
	case "_complete":
		for _, c := range complete(st, rest) {
			fmt.Printf("%s\t%s\n", c.value, c.about)
		}
		return 0, nil
	case "_statusline":
		claude.StatusLine(st, os.Stdin, os.Stdout)
		return 0, nil
	}
	if p, ok := core.Lookup(cmd); ok {
		if opt, optional := p.(core.OptionalCLI); optional && !opt.Installed() {
			return 1, fmt.Errorf("%s needs %q on PATH. Install it and run sr login %s default", p.Name(), opt.Executable(), p.Name())
		}
		return agent(st, p, rest)
	}
	return 2, fmt.Errorf("unknown command %q (run `sr help`)", cmd)
}

func provider(name string) (core.Provider, error) {
	p, ok := core.Lookup(name)
	if !ok {
		return nil, fmt.Errorf("unknown provider %q (have: %s)", name, strings.Join(core.ProviderNames(), ", "))
	}
	return p, nil
}

// passthrough runs a launch attached to the terminal and returns its exit code.
func passthrough(l core.Launch) (int, error) {
	cmd := l.Cmd(context.Background())
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), nil
	}
	if err != nil {
		return 1, err
	}
	return 0, nil
}

func login(st *store.Store, args []string) (int, error) {
	if len(args) == 3 && args[2] == "--token" {
		if err := loginToken(st, args[0], args[1], os.Stdin); err != nil {
			return 1, err
		}
		fmt.Fprintf(os.Stderr, "sr: %s/%s is ready\n", args[0], args[1])
		return 0, nil
	}
	if len(args) != 2 {
		return 2, errors.New("usage: sr login <provider> <name> [--token]")
	}
	p, err := provider(args[0])
	if err != nil {
		return 2, err
	}
	optional, isOptional := p.(core.OptionalCLI)
	if isOptional && !optional.Installed() {
		return 1, fmt.Errorf("install %s and put %q on PATH before signing in", p.Name(), optional.Executable())
	}
	acct, err := st.Account(p.Name(), args[1])
	if err != nil { // new account
		if acct, err = st.AddAccount(core.Account{Provider: p.Name(), Name: args[1], Native: isOptional && args[1] == "default", AddedAt: time.Now()}); err != nil {
			return 1, err
		}
	}
	if tp, ok := p.(core.TokenLogin); ok && tp.HasToken(acct) {
		return 1, fmt.Errorf("%s uses a token; replace it with --token, or run `sr remove %s %s` first", acct, p.Name(), acct.Name)
	}
	l, err := p.Base(acct, core.Profile{})
	if err != nil {
		return 1, err
	}
	fmt.Fprintf(os.Stderr, "sr: signing in to %s; make sure the browser is signed in to the account you want\n", acct)
	code, err := passthrough(l.With(p.LoginArgs()...))
	if err == nil && code == 0 {
		fmt.Fprintf(os.Stderr, "sr: %s is ready\n", acct)
	} else {
		fmt.Fprintf(os.Stderr, "sr: sign-in did not finish; run `sr login %s %s` to retry or `sr remove %s %s`\n",
			p.Name(), acct.Name, p.Name(), acct.Name)
	}
	return code, err
}

func remove(st *store.Store, args []string) (int, error) {
	if len(args) != 2 {
		return 2, errors.New("usage: sr remove <provider> <name>")
	}
	p, err := provider(args[0])
	if err != nil {
		return 2, err
	}
	acct, err := st.Account(p.Name(), args[1])
	if err != nil {
		return 1, err
	}
	if acct.Native {
		// The tool's own login is the user's, not ours to sign out.
		fmt.Fprintf(os.Stderr, "sr: forgetting %s; its login in %s itself is left untouched\n", acct, p.Name())
	} else if tp, ok := p.(core.TokenLogin); ok && tp.HasToken(acct) {
		// Other machines may share the token, so only forget this copy.
	} else if l, err := p.Base(acct, core.Profile{}); err == nil {
		// Signing out removes the token from the keychain.
		cmd := l.With(p.LogoutArgs()...).Cmd(context.Background())
		if out, err := cmd.CombinedOutput(); err != nil {
			fmt.Fprintf(os.Stderr, "sr: warning: %s sign-out failed, its token may remain in the keychain: %s\n",
				acct, strings.TrimSpace(string(out)))
		}
	}
	return 0, st.RemoveAccount(p.Name(), acct.Name)
}

func status(st *store.Store, args []string, out, warnings io.Writer) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(warnings)
	asJSON := fs.Bool("json", false, "print JSON")
	cached := fs.Bool("cached", false, "show saved usage without contacting providers")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if !*cached {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if err := pool.RefreshUsage(ctx, st); err != nil {
			fmt.Fprintln(warnings, "sr:", err)
		}
	}
	rows, err := pool.Status(st)
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rows)
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "PROVIDER\tACCOUNT\tSTATE\tUSAGE\tUPDATED")
	for _, r := range rows {
		state := "available"
		if r.AvailableAt != nil {
			state = "limited until " + r.AvailableAt.Local().Format("Mon 15:04")
		}
		var parts []string
		for _, w := range r.Windows {
			s := fmt.Sprintf("%s %.0f%%", w.Name, w.UsedPercent)
			if !w.ResetsAt.IsZero() {
				s += " (resets " + w.ResetsAt.Local().Format("Mon 15:04") + ")"
			}
			parts = append(parts, s)
		}
		use, updated := "unknown", "never"
		if len(parts) > 0 {
			use = strings.Join(parts, ", ")
		}
		if r.UsageUpdated != nil {
			age := time.Since(*r.UsageUpdated)
			updated = "just now"
			if age >= time.Minute {
				updated = age.Round(time.Minute).String() + " ago"
			}
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", r.Provider, r.Account, state, use, updated)
	}
	return tw.Flush()
}

// srFlags pulls sr's own --sr-* options out of the arguments meant for the
// agent. Anything after "--" is left alone.
func srFlags(st *store.Store, p core.Provider, args []string) (rest []string, opt supervisor.Options, err error) {
	for i, a := range args {
		switch {
		case a == "--":
			return append(rest, args[i:]...), opt, nil
		case strings.HasPrefix(a, "--sr-profile="):
			if opt.Profile, err = st.Profile(p.Name(), strings.TrimPrefix(a, "--sr-profile=")); err != nil {
				return nil, opt, err
			}
		case strings.HasPrefix(a, "--sr-account="):
			opt.Account = strings.TrimPrefix(a, "--sr-account=")
		case a == "--sr-no-switch":
			opt.NoSwitch = true
		case strings.HasPrefix(a, "--sr-"):
			return nil, opt, fmt.Errorf("unknown option %s", a)
		default:
			rest = append(rest, a)
		}
	}
	return rest, opt, nil
}

func choose(st *store.Store, p core.Provider, opt supervisor.Options, args ...string) (core.Account, error) {
	if opt.Account == "" {
		return pool.PickFresh(st, p, opt.Profile, nil, args...)
	}
	acct, err := st.Account(p.Name(), opt.Account)
	if err == nil {
		err = pool.Compatible(st, p, acct, opt.Profile)
	}
	return acct, err
}

func agent(st *store.Store, p core.Provider, args []string) (int, error) {
	rest, opt, err := srFlags(st, p, args)
	if err != nil {
		return 2, err
	}
	if rest, err = withDefaults(st, p, rest); err != nil {
		return 1, err
	}
	if p.Supervised(rest) {
		opt.ContinuePrompt = os.Getenv("SR_CONTINUE_PROMPT")
		return supervisor.Run(st, p, rest, opt)
	}
	acct, err := choose(st, p, opt, rest...)
	if err != nil {
		return 1, err
	}
	defer st.Lease(acct, opt.Profile)()
	l, err := p.Base(acct, opt.Profile)
	if err != nil {
		return 1, err
	}
	return passthrough(l.With(rest...))
}

func execCmd(st *store.Store, args []string) (int, error) {
	if len(args) < 1 {
		return 2, errors.New("usage: sr exec <provider> [--sr-account=<name>] -- command [args...]")
	}
	p, err := provider(args[0])
	if err != nil {
		return 2, err
	}
	rest, opt, err := srFlags(st, p, args[1:])
	if err != nil {
		return 2, err
	}
	if len(rest) > 0 && rest[0] == "--" {
		rest = rest[1:]
	}
	if len(rest) == 0 {
		return 2, errors.New("sr exec: no command given")
	}
	acct, err := choose(st, p, opt)
	if err != nil {
		return 1, err
	}
	defer st.Lease(acct, opt.Profile)()
	l, err := p.Base(acct, opt.Profile)
	if err != nil {
		return 1, err
	}
	l.Bin, l.Args = rest[0], rest[1:]
	return passthrough(l.WithEnv("SR_PROVIDER="+p.Name(), "SR_ACCOUNT="+acct.Name))
}

func serve(st *store.Store, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := fs.String("addr", "127.0.0.1:8787", "address to listen on")
	keyFile := fs.String("key-file", "", "file holding the API key clients must send (default: $SR_API_KEY)")
	cert := fs.String("tls-cert", "", "TLS certificate file (serve HTTPS)")
	tlsKey := fs.String("tls-key", "", "TLS private key file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	key := os.Getenv("SR_API_KEY")
	if *keyFile != "" {
		b, err := os.ReadFile(*keyFile)
		if err != nil {
			return err
		}
		if key = strings.TrimSpace(string(b)); key == "" {
			return fmt.Errorf("%s is empty", *keyFile)
		}
	}
	if !daemon.Loopback(*addr) && key == "" {
		return errors.New("refusing to listen on a non-loopback address without an API key (set SR_API_KEY or --key-file)")
	}
	if (*cert == "") != (*tlsKey == "") {
		return errors.New("--tls-cert and --tls-key must be given together")
	}
	_, portText, _ := net.SplitHostPort(*addr)
	port, _ := strconv.Atoi(portText)
	srv := &server.Server{Store: st, APIKey: key, Port: port}
	scheme := "http"
	if *cert != "" {
		scheme = "https"
	}
	fmt.Fprintf(os.Stderr, "sr: serving chat completions on %s://%s/v1\n", scheme, *addr)
	if *cert != "" {
		return http.ListenAndServeTLS(*addr, *cert, *tlsKey, srv.Handler())
	}
	return http.ListenAndServe(*addr, srv.Handler())
}

func daemonCmd(st *store.Store, args []string) (int, error) {
	const use = "usage: sr daemon install [--addr host:port] [--tailscale] [--tls-cert file --tls-key file] | pair | uninstall | status | key"
	if len(args) == 0 {
		return 2, errors.New(use)
	}
	d, err := daemon.New(st.Root)
	if err != nil {
		return 1, err
	}
	switch args[0] {
	case "install":
		fs := flag.NewFlagSet("daemon install", flag.ContinueOnError)
		addr := fs.String("addr", "127.0.0.1:8787", "address to listen on")
		cert := fs.String("tls-cert", "", "TLS certificate file")
		tlsKey := fs.String("tls-key", "", "TLS private key file")
		ts := fs.Bool("tailscale", false, "publish inside your tailnet over HTTPS (tailscale serve)")
		if err := fs.Parse(args[1:]); err != nil {
			return 2, err
		}
		if (*cert == "") != (*tlsKey == "") {
			return 2, errors.New("--tls-cert and --tls-key must be given together")
		}
		created, err := d.Install(daemon.Config{Addr: *addr, TLSCert: *cert, TLSKey: *tlsKey, Tailscale: *ts})
		if err != nil {
			return 1, err
		}
		fmt.Fprintf(os.Stderr, "sr: daemon installed and started (%s)\n    unit: %s\n    logs: %s\n", *addr, d.UnitPath(), d.LogHint())
		if created {
			fmt.Fprintf(os.Stderr, "    a new API key was generated; print it with `sr daemon key`\n")
		}
		if *ts {
			fmt.Fprintln(os.Stderr, "    published to your tailnet over HTTPS; connect an app with `sr daemon pair`")
		}
		if !daemon.Loopback(*addr) && *cert == "" {
			fmt.Fprintln(os.Stderr, "    warning: listening beyond this machine without TLS; the API key and all traffic are sent in the clear")
		}
		return 0, nil
	case "uninstall", "remove":
		if err := d.Uninstall(); err != nil {
			return 1, err
		}
		fmt.Fprintf(os.Stderr, "sr: daemon stopped and removed (the API key in %s is kept)\n", d.KeyPath())
		return 0, nil
	case "status":
		fmt.Println(d.Status())
		return 0, nil
	case "pair":
		link, address, err := d.PairingLink()
		if err != nil {
			return 1, err
		}
		code, err := daemon.QR(link)
		if err != nil {
			return 1, err
		}
		fmt.Printf("Scan this in the app, or open the link on the device, to connect to %s\n\n%s\n%s\n\n"+
			"The code contains this server's API key: treat it like a password.\n", address, code, link)
		return 0, nil
	case "key":
		b, err := os.ReadFile(d.KeyPath())
		if err != nil {
			return 1, errors.New("no API key yet; `sr daemon install` creates one")
		}
		fmt.Println(strings.TrimSpace(string(b)))
		return 0, nil
	}
	return 2, errors.New(use)
}

// hook implements `sr _hook`: append the hook's JSON input to the session's
// event file. It prints nothing, because hook output can reach the model.
func hook() error {
	path := os.Getenv("SR_EVENT_FILE")
	if path == "" {
		return nil
	}
	in, err := io.ReadAll(io.LimitReader(os.Stdin, 4<<20))
	if err != nil {
		return err
	}
	// Hooks may contain the user's prompt, environment and tool results.
	// Retain only the fields needed for limit detection and session IDs.
	var event map[string]json.RawMessage
	if json.Unmarshal(in, &event) != nil {
		return nil
	}
	for k := range event {
		switch k {
		case "hook_event_name", "session_id", "transcript_path", "permission_mode", "hookEventName", "sessionId", "conversationId", "rootConversationId", "agentId", "terminationReason", "error":
		default:
			delete(event, k)
		}
	}
	line, _ := json.Marshal(event)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return err
}

func profile(st *store.Store, args []string) (int, error) {
	if len(args) == 0 || args[0] == "list" || args[0] == "ls" {
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "PROVIDER\tPROFILE\tPATH")
		for _, name := range core.ProviderNames() {
			fmt.Fprintf(tw, "%s\tdefault\t(the tool's own configuration)\n", name)
			for _, pr := range st.Profiles(name) {
				fmt.Fprintf(tw, "%s\t%s\t%s\n", name, pr.Name, pr.Dir)
			}
		}
		return 0, tw.Flush()
	}
	const use = "usage: sr profile create|path|remove <provider> <name> [--from <profile>|default]"
	if len(args) < 3 {
		return 2, errors.New(use)
	}
	p, err := provider(args[1])
	if err != nil {
		return 2, err
	}
	name := args[2]
	switch args[0] {
	case "path":
		pr, err := st.Profile(p.Name(), name)
		if err != nil {
			return 1, err
		}
		fmt.Println(pr.Dir)
		return 0, nil
	case "remove", "rm":
		return 0, st.RemoveProfile(p.Name(), name)
	case "create", "new":
		var from *core.Profile
		switch rest := args[3:]; {
		case len(rest) == 0:
		case len(rest) == 2 && rest[0] == "--from":
			src, err := st.Profile(p.Name(), rest[1])
			if err != nil {
				return 1, err
			}
			from = &src
		case len(rest) == 1 && strings.HasPrefix(rest[0], "--from="):
			src, err := st.Profile(p.Name(), strings.TrimPrefix(rest[0], "--from="))
			if err != nil {
				return 1, err
			}
			from = &src
		default:
			return 2, errors.New(use)
		}
		dir, err := st.NewProfileDir(p.Name(), name)
		if err != nil {
			return 1, err
		}
		if err := p.NewProfile(dir, from); err != nil {
			os.RemoveAll(dir)
			return 1, err
		}
		fmt.Fprintf(os.Stderr, "sr: created %s profile %q at %s\n    use it with: sr %s --sr-profile=%s\n",
			p.Name(), name, dir, p.Name(), name)
		return 0, nil
	}
	return 2, errors.New(use)
}
