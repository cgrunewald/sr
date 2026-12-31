package cli

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"text/tabwriter"

	"sr/internal/core"
	"sr/internal/store"
)

// defaultArgs returns the options sr adds to a provider's runs.
func defaultArgs(st *store.Store, p core.Provider) ([]string, error) {
	args, ok, err := st.Defaults(p.Name())
	if d, has := p.(core.DefaultArgs); has && !ok && err == nil {
		args = d.DefaultArgs()
	}
	return args, err
}

// Options that add up when given more than once.
var repeatable = core.Set("--add-dir", "-c", "--config", "--enable", "--disable")

func flagName(arg string) string {
	name, _, _ := strings.Cut(arg, "=")
	if name == "-m" {
		return "--model"
	}
	return name
}

// withDefaults adds the default options to args. One that the user also typed
// is dropped, because some CLIs reject a repeated option.
func withDefaults(st *store.Store, p core.Provider, args []string) ([]string, error) {
	if len(args) > 0 {
		first := flagName(args[0])
		if slices.Contains([]string{"-h", "--help", "-v", "-V", "--version"}, first) ||
			!strings.HasPrefix(first, "-") && !p.Supervised(args[:1]) {
			return args, nil // help, or a subcommand with options of its own
		}
	}
	defaults, err := defaultArgs(st, p)
	if err != nil {
		return nil, err
	}
	typed := map[string]bool{}
	for _, a := range args {
		if a == "--" {
			break
		}
		if strings.HasPrefix(a, "-") {
			typed[flagName(a)] = true
		}
	}
	var out []string
	// Codex looks for these as the first word.
	if p.Name() == "codex" && len(args) > 0 && (args[0] == "resume" || args[0] == "fork") {
		out, args = append(out, args[0]), args[1:]
	}
	rules, hasRules := p.(core.DefaultArgs)
	keep := false
	for _, a := range defaults {
		if strings.HasPrefix(a, "-") { // otherwise a value of the previous option
			name := flagName(a)
			keep = (!typed[name] || repeatable[name]) && (!hasRules || rules.AllowsDefault(name, args))
		}
		if keep {
			out = append(out, a)
		}
	}
	return append(out, args...), nil
}

func defaults(st *store.Store, args []string, out io.Writer) (int, error) {
	const use = "usage: sr defaults [<provider> [--reset | -- options...]]"
	names := core.ProviderNames()
	if len(args) > 0 {
		p, err := provider(args[0])
		if err != nil {
			return 2, err
		}
		names = []string{p.Name()}
		switch rest := args[1:]; {
		case len(rest) == 0:
		case len(rest) == 1 && rest[0] == "--reset":
			err = st.SetDefaults(p.Name(), nil)
		case rest[0] == "--":
			if err := checkDefaults(p, rest[1:]); err != nil {
				return 2, err
			}
			err = st.SetDefaults(p.Name(), append([]string{}, rest[1:]...))
		default:
			return 2, errors.New(use)
		}
		if err != nil {
			return 1, err
		}
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "PROVIDER\tDEFAULT OPTIONS")
	for _, name := range names {
		p, _ := core.Lookup(name)
		list, err := defaultArgs(st, p)
		if err != nil {
			return 1, err
		}
		text := "(none)"
		if len(list) > 0 {
			text = shellWords(list)
		}
		fmt.Fprintf(tw, "%s\t%s\n", name, text)
	}
	return 0, tw.Flush()
}

func checkDefaults(p core.Provider, args []string) error {
	if len(args) == 0 {
		return nil
	}
	if !strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("default options must start with an option, not %q", args[0])
	}
	for _, a := range args {
		if a == "--" || strings.HasPrefix(a, "--sr-") {
			return fmt.Errorf("%s cannot be a default option", a)
		}
	}
	if !p.Supervised(args) {
		return errors.New("default options must leave the session interactive")
	}
	return nil
}

var plainWord = regexp.MustCompile(`^[A-Za-z0-9_./:=@%+,-]+$`)

func shellWords(args []string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		if quoted[i] = a; !plainWord.MatchString(a) {
			quoted[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
	}
	return strings.Join(quoted, " ")
}
