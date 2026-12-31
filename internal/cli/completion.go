package cli

import (
	"embed"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"sr/internal/core"
	"sr/internal/store"
)

//go:embed completions
var completionScripts embed.FS

// completion prints the script that connects a shell to `sr _complete`.
func completion(args []string, out io.Writer) (int, error) {
	const use = "usage: sr completion bash|fish|zsh"
	if len(args) != 1 {
		return 2, errors.New(use)
	}
	b, err := completionScripts.ReadFile("completions/sr." + args[0])
	if err != nil {
		return 2, fmt.Errorf("unsupported shell %q (%s)", args[0], use)
	}
	_, err = out.Write(b)
	return 0, err
}

type candidate struct{ value, about string }

// The shell scripts replace these with their own completions.
var (
	completeFiles   = []candidate{{":files", ""}}
	completeCommand = []candidate{{":command", ""}}
)

var topCommands = []candidate{
	{"login", "Sign in to another account"},
	{"status", "Refresh and show usage"},
	{"upgrade", "Update the installed agent CLIs"},
	{"remove", "Sign out of and forget an account"},
	{"profile", "Manage configuration profiles"},
	{"defaults", "Show or set the options passed on every run"},
	{"exec", "Run any command with an account's environment"},
	{"serve", "Serve the chat completions API"},
	{"daemon", "Run the API as a background service"},
	{"completion", "Print tab completions for a shell"},
	{"help", "Show help"},
}

var tlsFlags = []candidate{
	{"--addr", "Address to listen on"},
	{"--tls-cert", "TLS certificate file"},
	{"--tls-key", "TLS private key file"},
}

// complete lists what can replace the last word, given the words after "sr".
func complete(st *store.Store, words []string) []candidate {
	if len(words) == 0 {
		words = []string{""}
	}
	before, cur := words[:len(words)-1], words[len(words)-1]
	var out []candidate
	for _, c := range candidates(st, before, cur) {
		if strings.HasPrefix(c.value, ":") || strings.HasPrefix(c.value, cur) {
			out = append(out, c)
		}
	}
	return out
}

func candidates(st *store.Store, before []string, cur string) []candidate {
	if len(before) == 0 {
		return append(providerCandidates("Run %s with an available account"), topCommands...)
	}
	cmd, args := before[0], before[1:]
	switch cmd {
	case "login", "remove", "rm", "logout":
		switch len(args) {
		case 0:
			return providerCandidates("%s")
		case 1:
			return accountCandidates(st, args[0], "")
		case 2:
			if p, ok := core.Lookup(args[0]); ok && cmd == "login" {
				if _, ok := p.(core.TokenLogin); ok {
					return []candidate{{"--token", "Read a long-lived token from stdin"}}
				}
			}
		}
	case "upgrade", "update":
		return unused(providerCandidates("Update %s"), args)
	case "status", "accounts", "ls":
		return unused([]candidate{{"--json", "Print JSON"}, {"--cached", "Show saved usage without contacting providers"}}, args)
	case "profile", "profiles":
		return profileArgs(st, args)
	case "defaults":
		switch len(args) {
		case 0:
			return providerCandidates("%s")
		case 1:
			return []candidate{{"--", "Replace the options with those that follow"}, {"--reset", "Go back to sr's own"}}
		}
		if args[1] == "--" {
			return completeFiles
		}
	case "exec":
		if len(args) == 0 {
			return providerCandidates("Use a %s account")
		}
		if i := slices.Index(args, "--"); i >= 0 {
			if i == len(args)-1 {
				return completeCommand
			}
			return completeFiles
		}
		return append(srOptions(st, args[0], cur), candidate{"--", "End of sr options"})
	case "serve":
		return flagArgs(append([]candidate{{"--key-file", "File holding the API key"}}, tlsFlags...), args)
	case "daemon":
		if len(args) == 0 {
			return []candidate{
				{"install", "Install and start the service"},
				{"pair", "Show a QR code and link to connect an app"},
				{"status", "Show whether the service is running"},
				{"key", "Print the API key"},
				{"uninstall", "Stop and remove the service"},
			}
		}
		if args[0] == "install" {
			return flagArgs(append([]candidate{{"--tailscale", "Publish inside your tailnet over HTTPS"}}, tlsFlags...), args[1:])
		}
	case "completion", "completions":
		if len(args) == 0 {
			return []candidate{{"bash", ""}, {"fish", ""}, {"zsh", ""}}
		}
	default:
		if _, ok := core.Lookup(cmd); !ok {
			return nil
		}
		// Everything but sr's own options belongs to the agent.
		if strings.HasPrefix(cur, "-") && !slices.Contains(args, "--") {
			return srOptions(st, cmd, cur)
		}
		return completeFiles
	}
	return nil
}

func profileArgs(st *store.Store, args []string) []candidate {
	if len(args) == 0 {
		return []candidate{
			{"list", "List configuration profiles"},
			{"create", "Create a blank profile or copy another"},
			{"path", "Print a profile's folder"},
			{"remove", "Delete a profile"},
		}
	}
	create := args[0] == "create" || args[0] == "new"
	if !create && !slices.Contains([]string{"path", "remove", "rm"}, args[0]) {
		return nil
	}
	switch {
	case len(args) == 1:
		return providerCandidates("%s")
	case len(args) == 2 && !create:
		return profileCandidates(st, args[1], "", false)
	case len(args) == 3 && create:
		return []candidate{{"--from", "Copy this profile"}}
	case len(args) == 4 && create && args[3] == "--from":
		return profileCandidates(st, args[1], "", true)
	}
	return nil
}

// srOptions lists the --sr-* options, or the names that fit the one being typed.
func srOptions(st *store.Store, provider, cur string) []candidate {
	const account, profile = "--sr-account=", "--sr-profile="
	switch {
	case strings.HasPrefix(cur, account):
		return accountCandidates(st, provider, account)
	case strings.HasPrefix(cur, profile):
		return profileCandidates(st, provider, profile, true)
	}
	return []candidate{
		{account, "Use this account instead of picking one"},
		{profile, "Run with this configuration profile"},
		{"--sr-no-switch", "Never switch accounts mid-session"},
	}
}

func flagArgs(flags []candidate, args []string) []candidate {
	if len(args) > 0 {
		switch args[len(args)-1] {
		case "--addr":
			return nil
		case "--key-file", "--tls-cert", "--tls-key":
			return completeFiles
		}
	}
	return unused(flags, args)
}

func unused(all []candidate, args []string) []candidate {
	return slices.DeleteFunc(all, func(c candidate) bool { return slices.Contains(args, c.value) })
}

func providerCandidates(about string) []candidate {
	var out []candidate
	for _, name := range core.ProviderNames() {
		out = append(out, candidate{name, fmt.Sprintf(about, name)})
		if name == "antigravity" {
			out = append(out, candidate{"agy", fmt.Sprintf(about, name)})
		}
	}
	return out
}

func accountCandidates(st *store.Store, provider, prefix string) []candidate {
	p, ok := core.Lookup(provider)
	if !ok {
		return nil
	}
	accounts, _ := st.Accounts()
	var out []candidate
	for _, a := range accounts {
		if a.Provider == p.Name() {
			out = append(out, candidate{prefix + a.Name, p.Name() + " account"})
		}
	}
	return out
}

func profileCandidates(st *store.Store, provider, prefix string, withDefault bool) []candidate {
	p, ok := core.Lookup(provider)
	if !ok {
		return nil
	}
	var out []candidate
	if withDefault {
		out = append(out, candidate{prefix + "default", "The tool's own configuration"})
	}
	for _, pr := range st.Profiles(p.Name()) {
		out = append(out, candidate{prefix + pr.Name, p.Name() + " profile"})
	}
	return out
}
