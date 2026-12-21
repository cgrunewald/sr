package core

import (
	"reflect"
	"testing"
	"time"
)

func TestCarryOver(t *testing.T) {
	spec := ArgSpec{
		Bool:  Set("--verbose", "-c"),
		Multi: Set("--add-dir"),
		Strip: Set("-c", "--resume", "--session-id"),
	}
	cases := []struct{ in, want []string }{
		{[]string{"fix the bug"}, nil},
		{[]string{"--model", "opus", "fix the bug"}, []string{"--model", "opus"}},
		{[]string{"--model=opus", "--verbose", "prompt"}, []string{"--model=opus", "--verbose"}},
		{[]string{"-c", "--model", "opus"}, []string{"--model", "opus"}},
		{[]string{"--resume", "abc", "--verbose"}, []string{"--verbose"}},
		{[]string{"--session-id=abc", "--add-dir", "a", "b", "--verbose", "prompt"},
			[]string{"--add-dir", "a", "b", "--verbose"}},
		{[]string{"resume", "abc", "--model", "x"}, []string{"--model", "x"}},
		{[]string{"--model", "x", "--", "--not-a-flag"}, []string{"--model", "x"}},
	}
	for _, c := range cases {
		if got := spec.CarryOver(c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("CarryOver(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestUsageAvailability(t *testing.T) {
	now := time.Now()
	soon, later := now.Add(time.Hour), now.Add(48*time.Hour)
	u := Usage{Windows: []Window{{"5h", 100, soon}, {"7d", 40, later}}}
	if got := u.AvailableAt(now); !got.Equal(soon) {
		t.Fatalf("AvailableAt = %v, want the full window's reset %v", got, soon)
	}
	if u.MaxUsed(now) != 100 {
		t.Fatalf("MaxUsed = %v", u.MaxUsed(now))
	}
	// A window whose reset time has passed no longer counts.
	past := Usage{Windows: []Window{{"5h", 100, now.Add(-time.Minute)}}}
	if past.AvailableAt(now).After(now) || past.MaxUsed(now) != 0 {
		t.Fatal("an expired window still blocks the account")
	}
}

func TestMarkLimited(t *testing.T) {
	now := time.Now()
	reset := now.Add(3 * time.Hour)
	u := Usage{Windows: []Window{{"5h", 97, reset}, {"7d", 10, now.Add(100 * time.Hour)}}}
	u.MarkLimited(now, time.Minute)
	if !u.LimitedUntil.Equal(reset) {
		t.Fatalf("LimitedUntil = %v, want the nearly-full window's reset", u.LimitedUntil)
	}
	unknown := Usage{}
	unknown.MarkLimited(now, 30*time.Minute)
	if !unknown.LimitedUntil.Equal(now.Add(30 * time.Minute)) {
		t.Fatal("fallback not applied when no reset time is known")
	}
}
