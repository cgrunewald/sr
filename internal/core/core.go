// Package core defines the types shared by every part of sr: accounts, usage,
// the Provider interface that each agent CLI implements, and the events a
// provider reports while a session runs.
package core

import (
	"bufio"
	"context"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"
)

// Window is one rate-limit window of an account (for example "5h" or "7d").
type Window struct {
	Name        string    `json:"name"`
	UsedPercent float64   `json:"used_percent"`
	ResetsAt    time.Time `json:"resets_at,omitempty"`
}

// Usage is the last known usage of an account.
type Usage struct {
	Windows      []Window             `json:"windows,omitempty"`
	Plan         string               `json:"plan,omitempty"`
	UpdatedAt    time.Time            `json:"updated_at,omitempty"`
	LimitedUntil time.Time            `json:"limited_until,omitempty"`
	GroupLimits  map[string]time.Time `json:"group_limits,omitempty"`
}

// ForGroup returns the windows and any explicit limit for one model family.
// An empty prefix means the provider has a single shared quota.
func (u Usage) ForGroup(prefix string) Usage {
	if prefix == "" {
		return u
	}
	var matching []Window
	for _, w := range u.Windows {
		if strings.HasPrefix(w.Name, prefix) {
			matching = append(matching, w)
		}
	}
	u.Windows = matching
	if at := u.GroupLimits[prefix]; at.After(u.LimitedUntil) {
		u.LimitedUntil = at
	}
	return u
}

// MaxUsed returns the highest used percentage across windows that have not
// reset yet.
func (u Usage) MaxUsed(now time.Time) float64 {
	max := 0.0
	for _, w := range u.Windows {
		if !w.ResetsAt.IsZero() && !w.ResetsAt.After(now) {
			continue
		}
		if w.UsedPercent > max {
			max = w.UsedPercent
		}
	}
	return max
}

// FullThreshold is the used percentage at which a window counts as exhausted.
const FullThreshold = 99.5

// AvailableAt returns when the account can next be used; a time that is not
// after now means it is available.
func (u Usage) AvailableAt(now time.Time) time.Time {
	at := u.LimitedUntil
	for _, w := range u.Windows {
		if w.UsedPercent >= FullThreshold && w.ResetsAt.After(at) {
			at = w.ResetsAt
		}
	}
	return at
}

// MarkLimited records that the account hit its limit now. The account stays
// unavailable until the exhausted window resets, or for fallback when no
// window says when that is.
func (u *Usage) MarkLimited(now time.Time, fallback time.Duration) {
	var until time.Time
	for _, w := range u.Windows {
		if w.UsedPercent >= 90 && w.ResetsAt.After(until) {
			until = w.ResetsAt
		}
	}
	if !until.After(now) {
		until = now.Add(fallback)
	}
	u.LimitedUntil = until
}

// Account is one signed-in identity for a provider.
type Account struct {
	Provider string    `json:"provider"`
	Name     string    `json:"name"`
	Native   bool      `json:"native,omitempty"` // uses the tool's own default login location
	AddedAt  time.Time `json:"added_at"`
	Home     string    `json:"-"` // per-account directory, filled in by the store
}

func (a Account) String() string { return a.Provider + "/" + a.Name }

// Profile is a named set of agent configuration (settings, skills, plugins)
// that is independent of which account runs it. The zero value is the tool's
// own default configuration.
type Profile struct {
	Name string
	Dir  string
}

func (p Profile) IsDefault() bool { return p.Name == "" }

func (p Profile) String() string {
	if p.IsDefault() {
		return "default"
	}
	return p.Name
}

// Launch describes a process to start.
type Launch struct {
	Bin     string
	Args    []string
	Set     []string // KEY=VALUE
	Unset   []string // variable names to remove from the inherited environment
	Dir     string
	Stdin   string
	Notice  string // optional message to show before an interactive launch
	Cleanup func() // release per-launch resources after the process stops
}

// With returns a copy with extra arguments appended.
func (l Launch) With(args ...string) Launch {
	l.Args = append(append([]string{}, l.Args...), args...)
	return l
}

// WithEnv returns a copy with extra KEY=VALUE pairs.
func (l Launch) WithEnv(kv ...string) Launch {
	l.Set = append(append([]string{}, l.Set...), kv...)
	return l
}

// Environ builds the child environment.
func (l Launch) Environ() []string {
	drop := map[string]bool{}
	for _, k := range l.Unset {
		drop[k] = true
	}
	for _, kv := range l.Set {
		drop[strings.SplitN(kv, "=", 2)[0]] = true
	}
	var env []string
	for _, kv := range os.Environ() {
		if !drop[strings.SplitN(kv, "=", 2)[0]] {
			env = append(env, kv)
		}
	}
	return append(env, l.Set...)
}

// Cmd builds an exec.Cmd. Standard streams are left unset.
func (l Launch) Cmd(ctx context.Context) *exec.Cmd {
	cmd := exec.CommandContext(ctx, l.Bin, l.Args...)
	cmd.Env = l.Environ()
	cmd.Dir = l.Dir
	if l.Stdin != "" {
		cmd.Stdin = strings.NewReader(l.Stdin)
	}
	return cmd
}

// Session is one supervised interactive session. It outlives account
// switches; EventFile changes on every launch.
type Session struct {
	ID             string
	Cwd            string
	EventFile      string
	AgentSessionID string // the agent CLI's own session id, once known
	Transcript     string // that session's log file, when the CLI reports it
	Mode           string // its current permission mode, when the CLI reports it
	Started        time.Time
	Resumed        bool // this launch resumes an existing agent session
	Profile        Profile
}

// Resume asks a provider to continue an existing agent session under another
// account. Prompt identifies the session and its transcript, so a CLI that
// cannot resume another account's session can start a new one with it.
type Resume struct {
	SessionID  string
	Transcript string // may be empty
	Mode       string // may be empty
	Prompt     string
}

type EventKind int

const (
	EventSession EventKind = iota // the agent session id became known or changed
	EventUsage                    // fresh usage numbers for the running account
	EventLimit                    // the running account hit its usage limit
)

type Event struct {
	Kind       EventKind
	SessionID  string
	Transcript string // with EventSession: the session's log file, if known
	Mode       string // with EventSession: the permission mode, if reported
	Usage      *Usage
	Detail     string
}

// Image is an image attached to a headless request.
type Image struct {
	MediaType string
	Data      []byte
}

// HeadlessRequest is a single non-interactive completion.
type HeadlessRequest struct {
	Model     string // empty means the provider's default
	System    string
	Prompt    string
	Images    []Image
	Dir       string // working directory; the same for every request, so sessions can be continued
	Tmp       string // an empty scratch directory for this request
	MaxTokens int    // 0 means no cap
	Effort    string // reasoning effort; empty means the default
	Schema    string // JSON Schema the reply must satisfy; empty means free text

	// Session asks the CLI to save the conversation so a later request can
	// continue it; it is the id to save under, for CLIs that accept one.
	// Empty means nothing is saved.
	Session string
	// Resume continues a saved conversation: Prompt is then only the new
	// turn. The provider's prompt cache can only match history sent this
	// way, as real turns.
	Resume *HeadlessSession
}

// HeadlessSession identifies a saved headless conversation.
type HeadlessSession struct {
	ID string
	// Running totals, for CLIs that report a session's usage cumulatively.
	InputTokens, CachedTokens, OutputTokens int
}

// HeadlessEvent is one parsed piece of a headless run's output.
type HeadlessEvent struct {
	Delta        string
	Done         bool
	Truncated    bool // with Done: the reply was cut off by MaxTokens
	Err          string
	Limited      bool
	Usage        *Usage // the account's subscription usage, when the CLI reports it
	InputTokens  int    // total prompt tokens, including cached ones
	CachedTokens int
	OutputTokens int
	Session      *HeadlessSession // the saved conversation, once its id is known
}

// LineParser turns one line of headless output into events.
type LineParser func(line []byte) []HeadlessEvent

// Provider adapts one agent CLI to sr. Adding a new CLI means implementing
// this interface and calling Register.
type Provider interface {
	Name() string
	// Base returns the launch (binary, account and profile environment,
	// mandatory arguments) that every invocation starts from. It also
	// prepares the account's home directory.
	Base(a Account, pr Profile) (Launch, error)
	// NewProfile fills a new profile directory. With from set, the
	// profile starts as a copy of that profile's customisations (the zero
	// Profile meaning the user's default configuration); otherwise blank.
	NewProfile(dir string, from *Profile) error
	// ExclusiveProfile reports whether an account can only run one
	// profile at a time (because the profile is applied to the account's
	// home directory rather than per process).
	ExclusiveProfile() bool
	// LoginArgs and LogoutArgs are appended to Base to sign in or out.
	LoginArgs() []string
	LogoutArgs() []string
	// Supervised reports whether the arguments start an interactive
	// session that sr should monitor; otherwise sr just runs the command.
	Supervised(args []string) bool
	// Interactive builds the launch for a new or resumed session, using
	// the session's profile.
	Interactive(a Account, s *Session, args []string, r *Resume) (Launch, error)
	// Watch reports events for the running session until ctx is done.
	Watch(ctx context.Context, a Account, s *Session, out chan<- Event)
	// Headless builds a one-shot streaming run with the default profile.
	Headless(a Account, req HeadlessRequest) (Launch, LineParser, error)
	// ResumeForks reports whether continuing a saved headless session
	// writes a new session and leaves the original as it was. Otherwise
	// the session itself moves on and can only be continued from its end.
	ResumeForks() bool
	// ForgetSession deletes a saved headless session.
	ForgetSession(id string)
	// ModelPrefixes lists model name prefixes this provider serves in the
	// API, and Models the names advertised as "<provider>/<name>".
	ModelPrefixes() []string
	Models() []string
	// HeadlessLimits names the HeadlessRequest features (as API parameter
	// names) this provider cannot honour.
	HeadlessLimits() []string
}

// OptionalCLI providers are discovered when installed, even in stores
// created by a version of sr that predates the adapter.
type OptionalCLI interface {
	Installed() bool
	Executable() string
}

// DefaultArgs providers have options that sr passes until the user configures
// others with "sr defaults".
type DefaultArgs interface {
	DefaultArgs() []string
	// AllowsDefault reports whether a default option can join args.
	AllowsDefault(flag string, args []string) bool
}

// Updater providers can update their CLI in place.
type Updater interface {
	Executable() string
	UpdateArgs() []string
}

// TokenLogin providers accept a long-lived subscription token instead of a
// browser sign-in.
type TokenLogin interface {
	CheckToken(token string) error
	SaveToken(a Account, token string) error
	HasToken(a Account) bool
}

var providers = map[string]Provider{}

func Register(p Provider) { providers[p.Name()] = p }

func Lookup(name string) (Provider, bool) {
	if name == "agy" {
		name = "antigravity"
	}
	p, ok := providers[name]
	return p, ok
}

func ProviderNames() []string {
	var names []string
	for n := range providers {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// TailLines calls fn for every complete line appended to path until ctx is
// done. The file may not exist yet. With fromEnd, existing content is skipped.
func TailLines(ctx context.Context, path string, fromEnd bool, fn func([]byte)) {
	var f *os.File
	defer func() {
		if f != nil {
			f.Close()
		}
	}()
	var r *bufio.Reader
	var partial []byte
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		if f == nil {
			if nf, err := os.Open(path); err == nil {
				f = nf
				if fromEnd {
					f.Seek(0, io.SeekEnd)
				}
				r = bufio.NewReaderSize(f, 1<<16)
			}
		}
		if f != nil {
			for {
				chunk, err := r.ReadBytes('\n')
				partial = append(partial, chunk...)
				if err != nil {
					break
				}
				fn(partial[:len(partial)-1])
				partial = partial[:0]
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// ArgSpec describes a CLI's flags well enough to carry a user's options over
// to a resumed session while dropping the prompt and session selectors.
type ArgSpec struct {
	Bool  map[string]bool // flags that take no value
	Multi map[string]bool // flags that take several values
	Strip map[string]bool // flags to remove, with their value if they have one
}

// Set builds a lookup set.
func Set(names ...string) map[string]bool {
	m := map[string]bool{}
	for _, n := range names {
		m[n] = true
	}
	return m
}

// CarryOver returns the flags from args that should be passed again on
// resume. Positional arguments (the prompt, subcommands) are dropped.
func (s ArgSpec) CarryOver(args []string) []string {
	var out []string
	isVal := func(i int) bool { return i < len(args) && !strings.HasPrefix(args[i], "-") }
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if !strings.HasPrefix(a, "-") {
			continue
		}
		name, _, hasEq := strings.Cut(a, "=")
		keep := !s.Strip[name]
		if keep {
			out = append(out, a)
		}
		if hasEq || s.Bool[name] {
			continue
		}
		for isVal(i + 1) {
			i++
			if keep {
				out = append(out, args[i])
			}
			if !s.Multi[name] {
				break
			}
		}
	}
	return out
}
