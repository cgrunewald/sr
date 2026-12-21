package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"sr/internal/core"
)

// Both native usage commands are read-only and need no model turn.
func (p Provider) ReadUsage(ctx context.Context, a core.Account, dir string) (core.Usage, error) {
	l := p.environment(a).With("usage", "--json")
	l.Dir = dir
	cmd := l.Cmd(ctx)
	cmd.WaitDelay = time.Second
	b, err := cmd.Output()
	if ctx.Err() != nil {
		return core.Usage{}, ctx.Err()
	}
	if err != nil {
		return core.Usage{}, fmt.Errorf("%s usage failed, check the CLI version and sign-in", p.Executable())
	}
	return p.parseUsage(b)
}

func (p Provider) parseUsage(b []byte) (core.Usage, error) {
	var u core.Usage
	if p == Grok {
		var v struct {
			Status, Period, Plan string
			UsedPercent          *float64
			ResetsAt             time.Time
		}
		if err := json.Unmarshal(b, &v); err != nil {
			return u, err
		}
		if (v.Status != "" && v.Status != "ok") || v.UsedPercent == nil || *v.UsedPercent < 0 {
			return u, errors.New("Grok did not report plan usage")
		}
		period := strings.ToLower(v.Period)
		switch period {
		case "weekly", "week":
			period = "7d"
		case "daily", "day":
			period = "1d"
		case "monthly":
			period = "month"
		case "":
			period = "plan"
		}
		u.Plan = v.Plan
		u.Windows = []core.Window{{Name: period, UsedPercent: *v.UsedPercent, ResetsAt: v.ResetsAt}}
		return u, nil
	}
	type group struct {
		Name    string
		Buckets []struct {
			ID, Window string
			Remaining  *float64  `json:"remaining_fraction"`
			Reset      time.Time `json:"reset_time"`
			Disabled   bool
		}
	}
	var v struct {
		Status  string
		Command struct{ Data struct{ Groups []group } }
		Groups  []group
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return u, err
	}
	if v.Status != "" && v.Status != "SUCCESS" {
		return u, errors.New("Antigravity did not report plan usage")
	}
	groups := v.Command.Data.Groups
	if len(groups) == 0 {
		groups = v.Groups
	}
	for _, g := range groups {
		for _, b := range g.Buckets {
			if b.Disabled || b.Remaining == nil || *b.Remaining < 0 || *b.Remaining > 1 {
				continue
			}
			name := b.ID
			if name == "" {
				name = strings.ToLower(g.Name) + "-" + b.Window
			}
			u.Windows = append(u.Windows, core.Window{Name: name, UsedPercent: (1 - *b.Remaining) * 100, ResetsAt: b.Reset})
		}
	}
	if len(u.Windows) == 0 {
		return u, errors.New("Antigravity did not report percentage quotas")
	}
	return u, nil
}

// Antigravity has independent Gemini and third-party quotas. Keep both
// in status, but rank accounts using only the requested model's group.
func (p Provider) QuotaGroup(args []string) string {
	if p != Antigravity {
		return ""
	}
	prefix := "gemini-"
	for i, arg := range args {
		if arg == "--" {
			break
		}
		k, v, eq := strings.Cut(arg, "=")
		if k != "--model" {
			continue
		}
		if !eq && i+1 < len(args) {
			v = args[i+1]
		}
		switch m := strings.ToLower(v); {
		case strings.HasPrefix(m, "claude"), strings.HasPrefix(m, "gpt"), strings.HasPrefix(m, "openai"):
			prefix = "3p-"
		default:
			prefix = "gemini-"
		}
	}
	return prefix
}
