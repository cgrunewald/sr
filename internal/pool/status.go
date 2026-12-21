package pool

import (
	"time"

	"sr/internal/core"
	"sr/internal/store"
)

// AccountStatus is an account with its last known usage. Usage is only
// refreshed while interactive sessions run, so UsageUpdated says how old it is.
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
