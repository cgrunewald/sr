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
	return refreshUsage(ctx, st, "", nil)
}

func refreshUsage(ctx context.Context, st *store.Store, provider string, exclude map[string]bool) error {
	accounts, err := st.Accounts()
	if err != nil {
		return err
	}
	// Bound the number of CLI processes, and report errors in account order.
	jobs := make(chan int, len(accounts))
	for i, a := range accounts {
		if (provider == "" || a.Provider == provider) && !exclude[a.Name] {
			jobs <- i
		}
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
					errs[i] = fmt.Errorf("%s: %w", a, err)
				}
			}
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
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
		return errors.New("no subscription usage reported")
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
		if at := u.AvailableAt(now); at.After(now) {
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
