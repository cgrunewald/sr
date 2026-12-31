// Package pool chooses which account to use. Every consumer (sessions,
// headless runs, the API server) goes through Pick.
package pool

import (
	"context"
	"fmt"
	"os"
	"time"

	"sr/internal/core"
	"sr/internal/store"
)

// Candidate is an available account with its last known usage.
type Candidate struct {
	Account core.Account
	Usage   core.Usage
}

// Strategy returns the index of the candidate to use. cands is never empty.
type Strategy func(cands []Candidate, now time.Time) int

// Headroom picks the account with the most unused quota; accounts are
// already in name order, which breaks ties.
func Headroom(cands []Candidate, now time.Time) int {
	best := 0
	for i, c := range cands {
		// An unreadable login must not look better than a verified one.
		known, bestKnown := len(c.Usage.Windows) > 0, len(cands[best].Usage.Windows) > 0
		if known && !bestKnown || known == bestKnown && c.Usage.MaxUsed(now) < cands[best].Usage.MaxUsed(now) {
			best = i
		}
	}
	return best
}

// PickFresh is Pick after refreshing the provider's old usage readings. Use it
// to start a CLI: one-shot runs do not report usage back, so a saved reading
// can be days old. A handoff skips the just-limited account even if its usage
// report has not caught up.
func PickFresh(st *store.Store, p core.Provider, pr core.Profile, exclude map[string]bool, args ...string) (core.Account, error) {
	if _, ok := p.(core.UsageReader); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		maxAge := 2 * time.Minute
		if len(exclude) > 0 {
			maxAge = 0 // a handoff always needs fresh data for the other accounts
		}
		if err := refreshUsage(ctx, st, p.Name(), exclude, maxAge); err != nil {
			fmt.Fprintln(os.Stderr, "sr:", err)
		}
	}
	return Pick(st, p, pr, exclude, args...)
}

// Default is the strategy used by Pick.
var Default Strategy = Headroom

// ErrExhausted means every account of the provider is at its limit.
type ErrExhausted struct {
	Provider string
	NextAt   time.Time // earliest time an account becomes available; zero if no accounts
}

func (e *ErrExhausted) Error() string {
	if e.NextAt.IsZero() {
		return fmt.Sprintf("no %s accounts available (add one with `sr login %s <name>`)", e.Provider, e.Provider)
	}
	return fmt.Sprintf("all %s accounts are at their limit; next one frees up at %s",
		e.Provider, e.NextAt.Local().Format("Mon 15:04"))
}

// Compatible reports why the account cannot run the profile right now, or nil.
func Compatible(st *store.Store, p core.Provider, a core.Account, pr core.Profile) error {
	if !p.ExclusiveProfile() {
		return nil
	}
	if a.Native && !pr.IsDefault() {
		return fmt.Errorf("%s uses %s's own home directory, which sr does not modify, so it can only run the default profile", a, p.Name())
	}
	for _, active := range st.ActiveProfiles(a) {
		if active != pr.Name {
			other := core.Profile{Name: active}
			return fmt.Errorf("%s is in use with profile %q; %s can run one profile per account at a time", a, other, p.Name())
		}
	}
	return nil
}

// Available returns the named account if it can run the profile and is not
// at its limit.
func Available(st *store.Store, p core.Provider, name string, pr core.Profile) (core.Account, bool) {
	a, err := st.Account(p.Name(), name)
	if err != nil || Compatible(st, p, a, pr) != nil {
		return a, false
	}
	now := time.Now()
	return a, !st.Usage(a.Provider, a.Name).AvailableAt(now).After(now)
}

// Pick returns the best available account of the provider that can run the
// profile, skipping the names in exclude.
func Pick(st *store.Store, p core.Provider, pr core.Profile, exclude map[string]bool, args ...string) (core.Account, error) {
	provider := p.Name()
	as, err := st.Accounts()
	if err != nil {
		return core.Account{}, err
	}
	now := time.Now()
	var cands []Candidate
	var next time.Time
	var blocked error // why an otherwise usable account cannot run the profile
	for _, a := range as {
		if a.Provider != provider || exclude[a.Name] {
			continue
		}
		if err := Compatible(st, p, a, pr); err != nil {
			blocked = err
			continue
		}
		u := forModel(p, st.Usage(a.Provider, a.Name), args)
		if at := u.AvailableAt(now); at.After(now) {
			if next.IsZero() || at.Before(next) {
				next = at
			}
			continue
		}
		cands = append(cands, Candidate{a, u})
	}
	if len(cands) == 0 {
		if next.IsZero() && blocked != nil {
			return core.Account{}, fmt.Errorf("no %s account can run profile %q: %w", provider, pr, blocked)
		}
		return core.Account{}, &ErrExhausted{Provider: provider, NextAt: next}
	}
	return cands[Default(cands, now)].Account, nil
}

func group(p core.Provider, args []string) string {
	if selector, ok := p.(interface{ QuotaGroup([]string) string }); ok {
		return selector.QuotaGroup(args)
	}
	return ""
}

func forModel(p core.Provider, u core.Usage, args []string) core.Usage {
	u = u.ForGroup(group(p, args))
	// Some plans do not specify the reset for a depleted bucket. Retry
	// after a short cooldown instead of treating it as available immediately.
	if _, ok := p.(core.OptionalCLI); ok {
		for _, w := range u.Windows {
			if w.UsedPercent >= core.FullThreshold && w.ResetsAt.IsZero() {
				if at := u.UpdatedAt.Add(30 * time.Minute); at.After(u.LimitedUntil) {
					u.LimitedUntil = at
				}
			}
		}
	}
	return u
}

// MarkLimited records a failed turn against just the affected quota.
func MarkLimited(p core.Provider, u *core.Usage, args []string, now time.Time, fallback time.Duration) {
	prefix := group(p, args)
	if prefix == "" {
		u.MarkLimited(now, fallback)
		return
	}
	selected := u.ForGroup(prefix)
	selected.MarkLimited(now, fallback)
	if u.GroupLimits == nil {
		u.GroupLimits = map[string]time.Time{}
	}
	u.GroupLimits[prefix] = selected.LimitedUntil
}
