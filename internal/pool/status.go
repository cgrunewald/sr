package pool

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"sr/internal/core"
	"sr/internal/store"
)

// AccountStatus is an account with its last known usage.
type AccountStatus struct {
	Provider     string        `json:"provider"`
	Account      string        `json:"account"`
	Native       bool          `json:"native"`
	Available    bool          `json:"available"`
	AvailableAt  *time.Time    `json:"available_at,omitempty"`
	Plan         string        `json:"plan,omitempty"`
	Windows      []core.Window `json:"windows"`
	UsageUpdated *time.Time    `json:"usage_updated_at,omitempty"`
}

// RefreshUsage checks all logins, including accounts currently marked as
// limited. A failed lookup leaves the last good snapshot and timestamp intact.
func RefreshUsage(ctx context.Context, st *store.Store) error {
	return refreshUsage(ctx, st, "", nil, 0)
}

func refreshUsage(ctx context.Context, st *store.Store, provider string, exclude map[string]bool, maxAge time.Duration) error {
	accounts, err := st.Accounts()
	if err != nil {
		return err
	}
	// Bound the number of CLI processes, and report errors in account order.
	jobs := make(chan int, len(accounts))
	for i, a := range accounts {
		if (provider != "" && a.Provider != provider) || exclude[a.Name] {
			continue
		}
		if maxAge > 0 && recentUsage(st.Usage(a.Provider, a.Name), time.Now(), maxAge) {
			continue
		}
		jobs <- i
	}
	close(jobs)
	errs := make([]error, len(accounts))
	var wg sync.WaitGroup
	for range min(4, len(accounts)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				a := accounts[i]
				if err := refreshAccount(ctx, st, a); err != nil {
					u := st.Usage(a.Provider, a.Name)
					fallback := "no saved reading"
					if !u.UpdatedAt.IsZero() && len(u.Windows) != 0 {
						fallback = "using saved reading from " + u.UpdatedAt.Local().Format("2006-01-02 15:04 MST")
					}
					errs[i] = fmt.Errorf("%s usage unavailable (%w, %s)", a, err, fallback)
				}
			}
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
}

// Don't repeat a lookup immediately after status or a provider status-line
// update. A reset, explicit limit or clock change invalidates this shortcut.
func recentUsage(u core.Usage, now time.Time, maxAge time.Duration) bool {
	age := now.Sub(u.UpdatedAt)
	if age < 0 || age >= maxAge || len(u.Windows) == 0 || !u.LimitedUntil.IsZero() || len(u.GroupLimits) > 0 {
		return false
	}
	for _, w := range u.Windows {
		if !w.ResetsAt.IsZero() && !w.ResetsAt.After(now) {
			return false
		}
	}
	return true
}

func refreshAccount(ctx context.Context, st *store.Store, a core.Account) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p, _ := core.Lookup(a.Provider)
	reader, ok := p.(core.UsageReader)
	if !ok {
		return errors.New("live usage unavailable")
	}
	dir, err := os.MkdirTemp("", "sr-usage-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	u, err := reader.ReadUsage(ctx, a, dir)
	if err != nil {
		return err
	}
	if len(u.Windows) == 0 {
		return errors.New("no live reading")
	}
	return st.SetWindows(a.Provider, a.Name, u)
}

// Status reports every account. Windows that have already reset are omitted.
func Status(st *store.Store) ([]AccountStatus, error) {
	as, err := st.Accounts()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	rows := []AccountStatus{}
	for _, a := range as {
		u := st.Usage(a.Provider, a.Name)
		r := AccountStatus{Provider: a.Provider, Account: a.Name, Native: a.Native, Plan: u.Plan, Windows: []core.Window{}}
		for _, w := range u.Windows {
			if w.ResetsAt.IsZero() || w.ResetsAt.After(now) {
				r.Windows = append(r.Windows, w)
			}
		}
		p, _ := core.Lookup(a.Provider)
		if at := forModel(p, u, nil).AvailableAt(now); at.After(now) {
			r.AvailableAt = &at
		} else {
			r.Available = true
		}
		if !u.UpdatedAt.IsZero() {
			updated := u.UpdatedAt
			r.UsageUpdated = &updated
		}
		rows = append(rows, r)
	}
	return rows, nil
}
