package core

import (
	"context"
	"encoding/json"
	"io"
)

// UsageReader is implemented by providers that can report subscription
// usage without starting a conversation. dir is an empty, private directory
// for this lookup, outside the current project.
type UsageReader interface {
	ReadUsage(ctx context.Context, a Account, dir string) (Usage, error)
}

// Control runs a short JSON exchange with the provider CLI. Keep stdin
// open until the reply arrives: Codex cancels pending requests on EOF.
func (l Launch) Control(ctx context.Context, exchange func(io.Writer, *json.Decoder) error) error {
	cmd := l.Cmd(ctx)
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer out.Close()
	if err := cmd.Start(); err != nil {
		return err
	}
	// A child of the CLI may inherit stdout and keep the pipe open.
	stop := context.AfterFunc(ctx, func() { out.Close() })
	defer stop()
	err = exchange(in, json.NewDecoder(out))
	in.Close()
	out.Close()
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	return waitErr
}
