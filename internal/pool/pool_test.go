package pool

import (
	"errors"
	"testing"
	"time"

	"sr/internal/core"
	"sr/internal/fake"
	"sr/internal/store"
)

func TestPick(t *testing.T) {
	t.Setenv("SR_HOME", t.TempDir())
	p := fake.Provider{}
	core.Register(p)
	st, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"a", "b", "c"} {
		if _, err := st.AddAccount(core.Account{Provider: "fake", Name: n}); err != nil {
			t.Fatal(err)
		}
	}
	later := time.Now().Add(time.Hour)
	set := func(name string, pct float64) {
		st.SetWindows("fake", name, core.Usage{Windows: []core.Window{{Name: "5h", UsedPercent: pct, ResetsAt: later}}})
	}
	set("a", 80)
	set("b", 20)
	set("c", 100)
	set("default", 60) // adopted automatically on first use

	if got, _ := Pick(st, p, core.Profile{}, nil); got.Name != "b" {
		t.Fatalf("picked %s, want b (most headroom)", got.Name)
	}
	if got, _ := Pick(st, p, core.Profile{}, map[string]bool{"b": true}); got.Name != "default" {
		t.Fatalf("picked %s, want default", got.Name)
	}
	_, err = Pick(st, p, core.Profile{}, map[string]bool{"a": true, "b": true, "default": true})
	var ex *ErrExhausted
	if !errors.As(err, &ex) || ex.NextAt.Unix() != later.Unix() {
		t.Fatalf("err = %v, want ErrExhausted with c's reset time", err)
	}
}

type exclusive struct{ fake.Provider }

func (exclusive) ExclusiveProfile() bool { return true }

// A provider that applies profiles to the account home can run only one
// profile per account at a time, and never a profile on the native account.
func TestPickRespectsExclusiveProfiles(t *testing.T) {
	t.Setenv("SR_HOME", t.TempDir())
	p := exclusive{}
	core.Register(p)
	st, _ := store.Open()
	for _, n := range []string{"a", "b"} {
		st.AddAccount(core.Account{Provider: "fake", Name: n})
	}
	lean := core.Profile{Name: "lean", Dir: t.TempDir()}
	a, _ := st.Account("fake", "a")
	release := st.Lease(a, core.Profile{}) // a is busy with the default profile
	if got, err := Pick(st, p, lean, nil); err != nil || got.Name != "b" {
		t.Fatalf("picked %v (%v), want b", got.Name, err)
	}
	if _, err := Pick(st, p, lean, map[string]bool{"b": true}); err == nil {
		t.Fatal("picked an account that is busy with another profile, or the native one")
	}
	release()
	if got, _ := Pick(st, p, lean, map[string]bool{"b": true}); got.Name != "a" {
		t.Fatalf("picked %q after the lease ended, want a", got.Name)
	}
}

func TestRecentUsage(t *testing.T) {
	now := time.Now()
	for name, tc := range map[string]struct {
		age, reset    time.Duration
		limited, want bool
	}{
		"recent":        {time.Minute, time.Hour, false, true},
		"old":           {2 * time.Minute, time.Hour, false, false},
		"reset":         {time.Minute, -time.Second, false, false},
		"limited":       {time.Minute, time.Hour, true, false},
		"clock changed": {-time.Second, time.Hour, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			u := core.Usage{UpdatedAt: now.Add(-tc.age), Windows: []core.Window{{Name: "5h", ResetsAt: now.Add(tc.reset)}}}
			if tc.limited {
				u.LimitedUntil = now.Add(time.Hour)
			}
			if got := recentUsage(u, now, 2*time.Minute); got != tc.want {
				t.Errorf("recent=%v, want %v", got, tc.want)
			}
		})
	}
}
