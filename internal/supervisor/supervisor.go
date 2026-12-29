// Package supervisor runs an interactive agent session and moves it to
// another account when the current one hits its usage limit.
package supervisor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/term"

	"sr/internal/core"
	"sr/internal/pool"
	"sr/internal/store"
)

type Options struct {
	Account        string        // start with this account instead of picking one
	Profile        core.Profile  // configuration profile for the whole session
	NoSwitch       bool          // monitor usage but never switch
	ContinuePrompt string        // what to do once the earlier session is restored
	KillGrace      time.Duration // time between SIGTERM and SIGKILL
	LimitFallback  time.Duration // how long an account stays benched when its reset time is unknown
}

func (o *Options) defaults() {
	if o.ContinuePrompt == "" {
		o.ContinuePrompt = "Continue where that session left off."
	}
	if o.KillGrace == 0 {
		o.KillGrace = 5 * time.Second
	}
	if o.LimitFallback == 0 {
		o.LimitFallback = 30 * time.Minute
	}
}

// handoffPrompt tells the agent which session it is continuing and where the
// history is. It has to work both for a CLI that restored the conversation
// and for one that starts afresh and must read it.
func handoffPrompt(provider string, s *core.Session, next string) string {
	msg := fmt.Sprintf("Resume the %s session %s. It reached its account's usage limit, so sr stopped it and continued here, "+
		"in the same folder, under a different account.", provider, s.AgentSessionID)
	if s.Transcript != "" {
		msg += fmt.Sprintf(" Its transcript is the JSONL file %s. Unless that conversation is already in your context, "+
			"read the transcript before doing anything else. It can be very large, so start at the end and work back until "+
			"you know the task, the user's instructions and what is done. Use your file reading and search tools, not shell "+
			"commands, because those may stop to ask for approval. Do not modify the transcript.", s.Transcript)
	}
	return msg + " The last user message may still be unanswered. Background tasks and subagents of that session have stopped, " +
		"so check the current state of the work before you repeat or rely on a step.\n\n" + next
}

func newID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// resetTerminal undoes the modes a killed TUI may have left on: alternate
// screen, hidden cursor, mouse reporting, bracketed paste, kitty keyboard.
const resetTerminal = "\x1b[?1049l\x1b[?25h\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?2004l\x1b[<u\x1b[0m"

// Run supervises a session until the agent exits and returns its exit code.
func Run(st *store.Store, p core.Provider, args []string, opt Options) (int, error) {
	opt.defaults()
	var acct core.Account
	var err error
	if opt.Account != "" {
		if acct, err = st.Account(p.Name(), opt.Account); err == nil {
			err = pool.Compatible(st, p, acct, opt.Profile)
		}
	} else {
		acct, err = pool.PickInteractive(st, p, opt.Profile, nil, args...)
	}
	if err != nil {
		return 1, err
	}
	fmt.Fprintf(os.Stderr, "sr: using %s\n", acct)
	cwd, _ := os.Getwd()
	sess := &core.Session{ID: newID(), Cwd: cwd, Profile: opt.Profile}

	fd := int(os.Stdin.Fd())
	var saved *term.State
	if term.IsTerminal(fd) {
		saved, _ = term.GetState(fd)
	}
	restore := func() {
		if saved != nil {
			term.Restore(fd, saved)
			os.Stdout.WriteString(resetTerminal)
		}
	}

	// The agent shares our terminal and handles Ctrl-C itself.
	signal.Ignore(syscall.SIGINT, syscall.SIGQUIT)
	forward := make(chan os.Signal, 4)
	signal.Notify(forward, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(forward)

	var resume *core.Resume
	for launch := 0; ; launch++ {
		sess.EventFile = filepath.Join(st.SessionsDir(), fmt.Sprintf("%s.%d.events", sess.ID, launch))
		sess.Started = time.Now()
		release := st.Lease(acct, opt.Profile)
		l, err := p.Interactive(acct, sess, args, resume)
		if err != nil {
			release()
			return 1, err
		}
		if l.Notice != "" {
			fmt.Fprintln(os.Stderr, "sr:", l.Notice)
		}
		l = l.WithEnv("SR_EVENT_FILE="+sess.EventFile, "SR_PROVIDER="+p.Name(),
			"SR_ACCOUNT="+acct.Name, "SR_SESSION="+sess.ID)
		cmd := l.Cmd(context.Background())
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Start(); err != nil {
			if l.Cleanup != nil {
				l.Cleanup()
			}
			release()
			return 1, fmt.Errorf("starting %s: %w", l.Bin, err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		events := make(chan core.Event, 16)
		go p.Watch(ctx, acct, sess, events)
		exited := make(chan error, 1)
		go func() { exited <- cmd.Wait() }()

		next, code := watch(st, p, acct, sess, cmd, events, exited, forward, opt, args...)
		cancel()
		if l.Cleanup != nil {
			l.Cleanup()
		}
		release()
		os.Remove(sess.EventFile)
		if next == nil {
			return code, nil
		}
		restore()
		fmt.Fprintf(os.Stderr, "\nsr: %s reached its usage limit; resuming session %s with %s\n", acct, sess.AgentSessionID, *next)
		if sess.Transcript != "" {
			fmt.Fprintf(os.Stderr, "sr: transcript: %s\n", sess.Transcript)
		}
		fmt.Fprintln(os.Stderr)
		acct = *next
		resume = &core.Resume{SessionID: sess.AgentSessionID, Transcript: sess.Transcript, Mode: sess.Mode,
			Prompt: handoffPrompt(p.Name(), sess, opt.ContinuePrompt)}
	}
}

// watch waits for the agent to exit or for a switch to become necessary. It
// returns the account to switch to (after stopping the agent), or nil and
// the exit code.
func watch(st *store.Store, p core.Provider, acct core.Account, sess *core.Session, cmd *exec.Cmd,
	events <-chan core.Event, exited <-chan error, forward <-chan os.Signal, opt Options, args ...string) (*core.Account, int) {
	for {
		select {
		case err := <-exited:
			return nil, exitCode(err)
		case sig := <-forward:
			cmd.Process.Signal(sig)
		case ev := <-events:
			switch ev.Kind {
			case core.EventSession:
				sess.AgentSessionID, sess.Transcript = ev.SessionID, ev.Transcript
				if ev.Mode != "" {
					sess.Mode = ev.Mode
				}
			case core.EventUsage:
				st.SetWindows(acct.Provider, acct.Name, *ev.Usage)
			case core.EventLimit:
				st.UpdateUsage(acct.Provider, acct.Name, func(u *core.Usage) {
					pool.MarkLimited(p, u, args, time.Now(), opt.LimitFallback)
				})
				if opt.NoSwitch {
					continue
				}
				if sess.AgentSessionID == "" {
					notify("sr: " + acct.String() + " is at its limit, but the session id is unknown so it cannot be moved")
					continue
				}
				next, err := pool.PickInteractive(st, p, sess.Profile, map[string]bool{acct.Name: true}, args...)
				if err != nil {
					notify("sr: " + err.Error())
					continue
				}
				stop(cmd, exited, opt.KillGrace)
				return &next, 0
			}
		}
	}
}

// notify tells the user something without drawing over the agent's UI: it
// sets the terminal title and rings the bell.
func notify(msg string) {
	if term.IsTerminal(int(os.Stderr.Fd())) {
		fmt.Fprintf(os.Stderr, "\x1b]0;%s\x07\x07", msg)
	} else {
		fmt.Fprintln(os.Stderr, msg)
	}
}

func stop(cmd *exec.Cmd, exited <-chan error, grace time.Duration) {
	cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-exited:
	case <-time.After(grace):
		cmd.Process.Kill()
		<-exited
	}
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ee.ExitCode() >= 0 {
			return ee.ExitCode()
		}
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal())
		}
	}
	return 1
}
