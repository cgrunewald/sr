// Package store persists sr's state under ~/.sr (or $SR_HOME). It never
// handles tokens: those stay in the OS keychain, the tool's own credential
// file, or a provider's token file inside the per-account directory.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"sr/internal/core"
)

type Store struct{ Root string }

func Open() (*Store, error) {
	root := os.Getenv("SR_HOME")
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		root = filepath.Join(home, ".sr")
	}
	s := &Store{Root: root}
	for _, d := range []string{"", "accounts", "usage", "sessions", "profiles", "leases"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o700); err != nil {
			return nil, err
		}
	}
	return s, os.Chmod(root, 0o700)
}

var nameRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

func ValidName(n string) bool { return nameRE.MatchString(n) }

func (s *Store) accountsPath() string { return filepath.Join(s.Root, "accounts.json") }

// AccountHome is the per-account directory handed to the provider.
func (s *Store) AccountHome(provider, name string) string {
	return filepath.Join(s.Root, "accounts", provider, name)
}

func (s *Store) defaultsPath() string { return filepath.Join(s.Root, "defaults.json") }

// Defaults returns the options configured for a provider. ok is false when
// none were, which differs from an empty list.
func (s *Store) Defaults(provider string) (args []string, ok bool, err error) {
	all := map[string][]string{}
	if err = readJSON(s.defaultsPath(), &all); errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	} else if err != nil {
		return nil, false, fmt.Errorf("reading %s: %w", s.defaultsPath(), err)
	}
	args, ok = all[provider]
	return args, ok, nil
}

// SetDefaults replaces a provider's configured options; nil forgets them.
func (s *Store) SetDefaults(provider string, args []string) error {
	return locked(s.defaultsPath(), func() error {
		all := map[string][]string{}
		if err := readJSON(s.defaultsPath(), &all); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("reading %s: %w", s.defaultsPath(), err)
		}
		if args == nil {
			delete(all, provider)
		} else {
			all[provider] = args
		}
		return writeJSON(s.defaultsPath(), all)
	})
}

func (s *Store) SessionsDir() string { return filepath.Join(s.Root, "sessions") }

// locked runs fn while holding an exclusive lock on path+".lock".
func locked(path string, fn func() error) error {
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return fn()
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s *Store) fill(as []core.Account) []core.Account {
	for i := range as {
		if !as[i].Native {
			as[i].Home = s.AccountHome(as[i].Provider, as[i].Name)
		}
	}
	sort.Slice(as, func(i, j int) bool { return as[i].String() < as[j].String() })
	return as
}

// Accounts also discovers newly installed optional CLIs in an existing store.
// Explicitly forgotten native accounts stay forgotten.
func (s *Store) Accounts() ([]core.Account, error) {
	var as []core.Account
	err := locked(s.accountsPath(), func() error {
		err := readJSON(s.accountsPath(), &as)
		first := errors.Is(err, os.ErrNotExist)
		if err != nil && !first {
			return err
		}
		changed := first
		seen := map[string]bool{}
		for _, a := range as {
			if a.Name == "default" {
				seen[a.Provider] = true
			}
		}
		for _, name := range core.ProviderNames() {
			if seen[name] {
				continue
			}
			p, _ := core.Lookup(name)
			if opt, ok := p.(core.OptionalCLI); ok {
				if !opt.Installed() {
					continue
				}
				if _, err := os.Stat(s.forgotten(name)); !os.IsNotExist(err) {
					continue
				}
			} else if !first {
				continue
			}
			as = append(as, core.Account{Provider: name, Name: "default", Native: true, AddedAt: time.Now()})
			changed = true
		}
		if changed {
			return writeJSON(s.accountsPath(), as)
		}
		return nil
	})
	return s.fill(as), err
}

func (s *Store) forgotten(provider string) string {
	return filepath.Join(s.Root, "accounts", provider, ".forgot-native")
}

func (s *Store) Account(provider, name string) (core.Account, error) {
	as, err := s.Accounts()
	if err != nil {
		return core.Account{}, err
	}
	for _, a := range as {
		if a.Provider == provider && a.Name == name {
			return a, nil
		}
	}
	return core.Account{}, fmt.Errorf("no %s account named %q (see `sr status`)", provider, name)
}

func (s *Store) AddAccount(a core.Account) (core.Account, error) {
	if !ValidName(a.Name) {
		return a, fmt.Errorf("invalid account name %q (use letters, digits, . _ -)", a.Name)
	}
	if _, err := s.Accounts(); err != nil { // make sure defaults exist first
		return a, err
	}
	err := locked(s.accountsPath(), func() error {
		var as []core.Account
		if err := readJSON(s.accountsPath(), &as); err != nil {
			return err
		}
		for _, x := range as {
			if x.Provider == a.Provider && x.Name == a.Name {
				return fmt.Errorf("%s already exists", a)
			}
		}
		return writeJSON(s.accountsPath(), append(as, a))
	})
	if err != nil {
		return a, err
	}
	if !a.Native {
		a.Home = s.AccountHome(a.Provider, a.Name)
		err = os.MkdirAll(a.Home, 0o700)
	}
	return a, err
}

// RemoveAccount forgets the account and deletes its directory and usage.
func (s *Store) RemoveAccount(provider, name string) error {
	err := locked(s.accountsPath(), func() error {
		var as, keep []core.Account
		if err := readJSON(s.accountsPath(), &as); err != nil {
			return err
		}
		for _, x := range as {
			if x.Provider != provider || x.Name != name {
				keep = append(keep, x)
				continue
			}
			p, _ := core.Lookup(provider)
			if _, optional := p.(core.OptionalCLI); x.Native && optional {
				path := s.forgotten(provider)
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					return err
				}
				if err := os.WriteFile(path, nil, 0600); err != nil {
					return err
				}
			}
		}
		if len(keep) == len(as) {
			return fmt.Errorf("no %s account named %q", provider, name)
		}
		return writeJSON(s.accountsPath(), keep)
	})
	if err != nil {
		return err
	}
	os.Remove(s.usagePath(provider, name))
	return os.RemoveAll(s.AccountHome(provider, name))
}

func (s *Store) usagePath(provider, name string) string {
	return filepath.Join(s.Root, "usage", provider+"."+name+".json")
}

func (s *Store) Usage(provider, name string) core.Usage {
	var u core.Usage
	readJSON(s.usagePath(provider, name), &u)
	return u
}

// UpdateUsage applies fn to the account's usage under a lock.
func (s *Store) UpdateUsage(provider, name string, fn func(*core.Usage)) error {
	path := s.usagePath(provider, name)
	return locked(path, func() error {
		var u core.Usage
		readJSON(path, &u)
		fn(&u)
		return writeJSON(path, u)
	})
}

// SetWindows records fresh usage numbers, keeping any limit mark.
func (s *Store) SetWindows(provider, name string, fresh core.Usage) error {
	return s.UpdateUsage(provider, name, func(u *core.Usage) {
		u.Windows = fresh.Windows
		if fresh.Plan != "" {
			u.Plan = fresh.Plan
		}
		u.UpdatedAt = time.Now()
		for prefix, until := range u.GroupLimits {
			g := fresh.ForGroup(prefix)
			if !until.After(u.UpdatedAt) || (len(g.Windows) > 0 && g.MaxUsed(u.UpdatedAt) < 90) {
				delete(u.GroupLimits, prefix)
			}
		}
		// An explicit limit takes precedence over reported percentages.
		if !fresh.LimitedUntil.IsZero() {
			u.LimitedUntil = fresh.LimitedUntil
		} else if fresh.MaxUsed(time.Now()) < 90 && len(fresh.Windows) > 0 {
			u.LimitedUntil = time.Time{}
		}
	})
}

func (s *Store) profileDir(provider, name string) string {
	return filepath.Join(s.Root, "profiles", provider, name)
}

// Profile returns a profile; the empty name is the default profile.
func (s *Store) Profile(provider, name string) (core.Profile, error) {
	if name == "" || name == "default" {
		return core.Profile{}, nil
	}
	dir := s.profileDir(provider, name)
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return core.Profile{}, fmt.Errorf("no %s profile named %q (create it with `sr profile create %s %s`)",
			provider, name, provider, name)
	}
	return core.Profile{Name: name, Dir: dir}, nil
}

func (s *Store) Profiles(provider string) []core.Profile {
	entries, _ := os.ReadDir(filepath.Join(s.Root, "profiles", provider))
	var out []core.Profile
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, core.Profile{Name: e.Name(), Dir: s.profileDir(provider, e.Name())})
		}
	}
	return out
}

// NewProfileDir reserves the directory for a new profile.
func (s *Store) NewProfileDir(provider, name string) (string, error) {
	if !ValidName(name) || name == "default" {
		return "", fmt.Errorf("invalid profile name %q", name)
	}
	dir := s.profileDir(provider, name)
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return "", err
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		if os.IsExist(err) {
			return "", fmt.Errorf("%s profile %q already exists", provider, name)
		}
		return "", err
	}
	return dir, nil
}

func (s *Store) RemoveProfile(provider, name string) error {
	if _, err := s.Profile(provider, name); err != nil || name == "" || name == "default" {
		return fmt.Errorf("no %s profile named %q", provider, name)
	}
	return os.RemoveAll(s.profileDir(provider, name))
}

func (s *Store) leasePrefix(a core.Account) string {
	return filepath.Join(s.Root, "leases", a.Provider+"."+a.Name+".")
}

// Lease records that this process is running the account with the profile
// and returns a function that ends the lease.
func (s *Store) Lease(a core.Account, pr core.Profile) func() {
	f, err := os.CreateTemp(filepath.Join(s.Root, "leases"), a.Provider+"."+a.Name+"."+strconv.Itoa(os.Getpid())+".*")
	if err != nil {
		return func() {}
	}
	f.WriteString(pr.Name)
	f.Close()
	return func() { os.Remove(f.Name()) }
}

// ActiveProfiles returns the profile names that live processes are running
// the account with. Leases of dead processes are removed.
func (s *Store) ActiveProfiles(a core.Account) []string {
	files, _ := filepath.Glob(s.leasePrefix(a) + "*")
	var out []string
	for _, f := range files {
		rest := strings.TrimPrefix(f, s.leasePrefix(a))
		pid, _ := strconv.Atoi(strings.SplitN(rest, ".", 2)[0])
		if pid <= 0 || syscall.Kill(pid, 0) == syscall.ESRCH {
			os.Remove(f)
			continue
		}
		b, err := os.ReadFile(f)
		if err == nil {
			out = append(out, string(b))
		}
	}
	return out
}
