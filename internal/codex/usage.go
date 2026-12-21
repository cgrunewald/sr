package codex

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"sr/internal/core"
)

// ReadUsage uses the app server's account API without opening a thread.
func (Provider) ReadUsage(ctx context.Context, a core.Account, dir string) (core.Usage, error) {
	l := accountLaunch(a).With("app-server")
	l.Dir = dir
	var u core.Usage
	err := l.Control(ctx, func(in io.Writer, out *json.Decoder) error {
		if _, err := io.WriteString(in, `{"id":1,"method":"initialize","params":{"clientInfo":{"name":"sr","version":"1"}}}`+"\n"); err != nil {
			return err
		}
		if err := readReply(out, "1", nil); err != nil {
			return err
		}
		if _, err := io.WriteString(in, `{"method":"initialized"}
{"id":2,"method":"account/rateLimits/read"}
`); err != nil {
			return err
		}
		var err error
		u, err = readUsage(out)
		return err
	})
	return u, err
}

// Notifications can arrive between the replies.
func readReply(out *json.Decoder, id string, result any) error {
	for {
		var msg struct {
			ID     json.RawMessage
			Result json.RawMessage
			Error  *struct{ Code int }
		}
		if err := out.Decode(&msg); err != nil {
			return err
		}
		if string(msg.ID) != id {
			continue
		}
		if msg.Error != nil || len(msg.Result) == 0 {
			return errors.New("Codex could not read plan usage")
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(msg.Result, result)
	}
}

func readUsage(out *json.Decoder) (core.Usage, error) {
	type window struct {
		UsedPercent        *float64
		WindowDurationMins int
		ResetsAt           int64
	}
	var result struct {
		RateLimits struct {
			Primary, Secondary   window
			PlanType             string
			RateLimitReachedType string
		}
	}
	if err := readReply(out, "2", &result); err != nil {
		return core.Usage{}, err
	}
	rl := result.RateLimits
	u := core.Usage{Plan: rl.PlanType}
	for _, w := range []window{rl.Primary, rl.Secondary} {
		if w.UsedPercent == nil {
			continue
		}
		cw := core.Window{Name: windowName(w.WindowDurationMins), UsedPercent: *w.UsedPercent}
		if w.ResetsAt > 0 {
			cw.ResetsAt = time.Unix(w.ResetsAt, 0)
		}
		u.Windows = append(u.Windows, cw)
	}
	if rl.RateLimitReachedType != "" {
		u.MarkLimited(time.Now(), 30*time.Minute)
	}
	return u, nil
}
