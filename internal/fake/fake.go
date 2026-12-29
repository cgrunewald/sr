// Package fake is a scriptable provider for tests.
package fake

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"sr/internal/core"
)

type Provider struct {
	// Script is the shell script run for interactive launches. It sees
	// SR_ACCOUNT, SR_EVENT_FILE and, when resuming, RESUME_ID,
	// RESUME_MODE and RESUME_PROMPT.
	Script string
	// HeadlessScript is run for headless requests; it sees FAKE_ACCOUNT.
	HeadlessScript string
	// Appends makes resumed headless sessions move on in place, the way
	// Codex's do, instead of forking.
	Appends bool
	// Forgotten, when set, receives the ids of deleted headless sessions.
	Forgotten func(id string)
}

func (p Provider) ResumeForks() bool { return !p.Appends }

func (p Provider) ForgetSession(id string) {
	if p.Forgotten != nil {
		p.Forgotten(id)
	}
}

func (Provider) Name() string             { return "fake" }
func (Provider) LoginArgs() []string      { return nil }
func (Provider) LogoutArgs() []string     { return nil }
func (Provider) ModelPrefixes() []string  { return []string{"fake"} }
func (Provider) Supervised([]string) bool { return true }

func (Provider) ExclusiveProfile() bool                 { return false }
func (Provider) NewProfile(string, *core.Profile) error { return nil }

func (Provider) Base(a core.Account, pr core.Profile) (core.Launch, error) {
	return core.Launch{Bin: "sh", Set: []string{"FAKE_ACCOUNT=" + a.Name, "FAKE_PROFILE=" + pr.Name}}, nil
}

func (p Provider) Interactive(a core.Account, s *core.Session, args []string, r *core.Resume) (core.Launch, error) {
	l, _ := p.Base(a, s.Profile)
	if r != nil {
		l = l.WithEnv("RESUME_ID="+r.SessionID, "RESUME_MODE="+r.Mode, "RESUME_PROMPT="+r.Prompt)
	}
	return l.With("-c", p.Script), nil
}

// Watch understands event lines {"session":"id"} and {"limit":true}.
func (Provider) Watch(ctx context.Context, a core.Account, s *core.Session, out chan<- core.Event) {
	core.TailLines(ctx, s.EventFile, false, func(line []byte) {
		var e struct {
			Session    string `json:"session"`
			Transcript string `json:"transcript"`
			Mode       string `json:"mode"`
			Limit      bool   `json:"limit"`
		}
		if json.Unmarshal(line, &e) != nil {
			return
		}
		if e.Session != "" {
			out <- core.Event{Kind: core.EventSession, SessionID: e.Session, Transcript: e.Transcript, Mode: e.Mode}
		}
		if e.Limit {
			out <- core.Event{Kind: core.EventLimit}
		}
	})
}

func (Provider) Models() []string         { return []string{"default"} }
func (Provider) HeadlessLimits() []string { return nil }

// Headless runs HeadlessScript with the prompt on stdin and FAKE_SYSTEM,
// FAKE_IMAGES (count), FAKE_SCHEMA, FAKE_EFFORT and FAKE_MAX_TOKENS set, plus FAKE_SESSION and FAKE_RESUME
// (session ids) when the conversation is saved or continued.
// Output lines: "DONE" ends the turn, "LIMIT" fails it as rate limited,
// "TRUNCATED" ends it as cut off, and any other line is a line of the reply.
func (p Provider) Headless(a core.Account, req core.HeadlessRequest) (core.Launch, core.LineParser, error) {
	l, _ := p.Base(a, core.Profile{})
	l = l.With("-c", p.HeadlessScript).WithEnv("FAKE_SYSTEM="+req.System,
		fmt.Sprintf("FAKE_IMAGES=%d", len(req.Images)), "FAKE_SCHEMA="+req.Schema,
		"FAKE_EFFORT="+req.Effort, fmt.Sprintf("FAKE_MAX_TOKENS=%d", req.MaxTokens), "FAKE_SESSION="+req.Session)
	if req.Resume != nil {
		l = l.WithEnv("FAKE_RESUME=" + req.Resume.ID)
	}
	l.Stdin = req.Prompt
	var saved *core.HeadlessSession
	if req.Session != "" {
		saved = &core.HeadlessSession{ID: req.Session}
		if req.Resume != nil && p.Appends {
			saved.ID = req.Resume.ID
		}
	}
	first := true
	return l, func(line []byte) []core.HeadlessEvent {
		switch s := strings.TrimRight(string(line), "\r"); s {
		case "DONE":
			return []core.HeadlessEvent{{Done: true, InputTokens: 3, CachedTokens: 1, OutputTokens: 2, Session: saved}}
		case "LIMIT":
			return []core.HeadlessEvent{{Done: true, Err: "usage limit reached", Limited: true}}
		case "TRUNCATED":
			return []core.HeadlessEvent{{Done: true, Truncated: true, InputTokens: 3, OutputTokens: 2}}
		default:
			if !first {
				s = "\n" + s
			}
			first = false
			return []core.HeadlessEvent{{Delta: s}}
		}
	}, nil
}
