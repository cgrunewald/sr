package claude

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"sr/internal/core"
)

// ReadUsage asks Claude Code for the plan part of /usage. No user turn is
// sent, and skip_behaviors avoids scanning the user's local transcripts.
func (Provider) ReadUsage(ctx context.Context, a core.Account, dir string) (core.Usage, error) {
	// Claude caches /usage in its config directory, independently of the
	// secure-storage directory. Isolate that cache even for the native login.
	l := loginLaunch(a, dir)
	l.Dir = dir
	l = l.With("-p", "--input-format", "stream-json", "--output-format", "stream-json",
		"--verbose", "--no-session-persistence", "--strict-mcp-config",
		"--settings", `{"disableAllHooks":true}`, "--tools", "")
	var u core.Usage
	err := l.Control(ctx, func(in io.Writer, out *json.Decoder) error {
		if _, err := io.WriteString(in, `{"type":"control_request","request_id":"usage","request":{"subtype":"get_usage","skip_behaviors":true}}`+"\n"); err != nil {
			return err
		}
		var err error
		u, err = readUsage(out)
		return err
	})
	return u, err
}

func readUsage(out *json.Decoder) (core.Usage, error) {
	type window struct {
		Used  *float64  `json:"utilization"` // already a percentage
		Reset time.Time `json:"resets_at"`
	}
	for {
		var msg struct {
			Type     string
			Response struct {
				ID       string `json:"request_id"`
				Subtype  string
				Response struct {
					Plan   string                     `json:"subscription_type"`
					Limits map[string]json.RawMessage `json:"rate_limits"`
				}
			}
		}
		if err := out.Decode(&msg); err != nil {
			return core.Usage{}, err
		}
		if msg.Type != "control_response" || msg.Response.ID != "usage" {
			continue
		}
		if msg.Response.Subtype != "success" {
			return core.Usage{}, errors.New("Claude Code could not read plan usage")
		}
		data := msg.Response.Response
		u := core.Usage{Plan: data.Plan}
		for _, item := range []struct{ key, name string }{{"five_hour", "5h"}, {"seven_day", "7d"}} {
			raw, ok := data.Limits[item.key]
			if !ok {
				continue
			}
			var w window
			if err := json.Unmarshal(raw, &w); err != nil {
				return core.Usage{}, err
			}
			if w.Used != nil {
				u.Windows = append(u.Windows, core.Window{Name: item.name, UsedPercent: *w.Used, ResetsAt: w.Reset})
			}
		}
		return u, nil
	}
}
