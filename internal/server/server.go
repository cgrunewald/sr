// Package server exposes the account pool as an OpenAI-compatible chat
// completions API. Each request runs the provider's own CLI headlessly under
// an account with headroom and translates its output.
//
// The CLIs take one prompt and return text, so some of the API is emulated:
// earlier turns are flattened into a transcript, function calling is a reply
// format the model is asked to follow, and stop sequences are applied to the
// output. Sampling controls (temperature and the like) cannot be passed on
// and are reported in the X-SR-Ignored-Params response header.
package server

import (
	"bufio"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"sr/internal/core"
	"sr/internal/pool"
	"sr/internal/store"
	"sr/internal/tailnet"
)

type Server struct {
	Store  *store.Store
	APIKey string // when set, requests must send it as a bearer token
	Port   int    // the port sr servers listen on, for finding others on the tailnet

	once  sync.Once
	index *sessionIndex
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/chat/completions", s.auth(s.chat))
	mux.HandleFunc("GET /v1/models", s.auth(s.models))
	mux.HandleFunc("GET /v1/models/{id...}", s.auth(s.model))
	mux.HandleFunc("GET /v1/usage", s.auth(s.usage))
	mux.HandleFunc("GET /v1/discover", s.auth(s.discover))
	mux.HandleFunc("GET "+tailnet.IdentityPath, s.identity)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "ok") })
	return mux
}

func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.APIKey != "" {
			got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if subtle.ConstantTimeCompare([]byte(got), []byte(s.APIKey)) != 1 {
				fail(w, http.StatusUnauthorized, "invalid_api_key", "missing or invalid API key")
				return
			}
		}
		next(w, r)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func errorBody(code, msg string) map[string]any {
	kind := code
	if code == "invalid_request_error" || code == "model_not_found" {
		kind = "invalid_request_error"
	}
	return map[string]any{"error": map[string]any{"message": msg, "type": kind, "param": nil, "code": code}}
}

func fail(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, errorBody(code, msg))
}

func modelIDs() []string {
	var ids []string
	for _, name := range core.ProviderNames() {
		p, _ := core.Lookup(name)
		for _, m := range p.Models() {
			ids = append(ids, name+"/"+m)
		}
	}
	return ids
}

func modelObject(id string) map[string]any {
	owner, _, _ := strings.Cut(id, "/")
	return map[string]any{"id": id, "object": "model", "created": 0, "owned_by": owner}
}

func (s *Server) models(w http.ResponseWriter, r *http.Request) {
	data := []any{}
	for _, id := range modelIDs() {
		data = append(data, modelObject(id))
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": data})
}

func (s *Server) model(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, _, err := Route(id); err != nil {
		fail(w, http.StatusNotFound, "model_not_found", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, modelObject(id))
}

// identity lets clients and other sr servers recognise this as an sr
// server. It needs no key and reveals only the host name.
func (s *Server) identity(w http.ResponseWriter, r *http.Request) {
	name, _ := os.Hostname()
	name, _, _ = strings.Cut(name, ".")
	writeJSON(w, http.StatusOK, map[string]any{"service": "sr", "name": name, "auth": s.APIKey != ""})
}

// discover lists the sr servers on this machine's tailnet, itself included.
func (s *Server) discover(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	port := s.Port
	if port == 0 {
		port = 8787
	}
	found, err := tailnet.Discover(ctx, port)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "tailnet_unavailable", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": found})
}

// usage reports each account's subscription usage. Times are Unix seconds.
// This endpoint is sr's own; it is not part of the OpenAI API.
func (s *Server) usage(w http.ResponseWriter, r *http.Request) {
	rows, err := pool.Status(s.Store)
	if err != nil {
		fail(w, http.StatusInternalServerError, "server_error", err.Error())
		return
	}
	unix := func(t *time.Time) any {
		if t == nil || t.IsZero() {
			return nil
		}
		return t.Unix()
	}
	data := []any{}
	for _, row := range rows {
		windows := []any{}
		for _, win := range row.Windows {
			resets := win.ResetsAt
			windows = append(windows, map[string]any{"name": win.Name, "used_percent": win.UsedPercent,
				"resets_at": unix(&resets)})
		}
		data = append(data, map[string]any{
			"object": "account_usage", "provider": row.Provider, "account": row.Account,
			"available": row.Available, "available_at": unix(row.AvailableAt), "plan": row.Plan,
			"windows": windows, "updated_at": unix(row.UsageUpdated),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": data})
}

// Route maps a requested model to a provider and the model name to pass to
// its CLI ("" for the CLI's default). "provider/model" is explicit;
// otherwise the model name's prefix decides.
func Route(model string) (core.Provider, string, error) {
	if name, rest, ok := strings.Cut(model, "/"); ok {
		if p, found := core.Lookup(name); found {
			if rest == "default" {
				rest = ""
			}
			return p, rest, nil
		}
	}
	for _, name := range core.ProviderNames() {
		p, _ := core.Lookup(name)
		if model == name {
			return p, "", nil
		}
		for _, prefix := range p.ModelPrefixes() {
			if strings.HasPrefix(model, prefix) {
				return p, model, nil
			}
		}
	}
	return nil, "", fmt.Errorf("no provider serves model %q (try %q)", model, "claude/default")
}

// choice is one finished completion.
type choice struct {
	text       string
	calls      []toolCall
	finish     string
	in, cached int
	out        int
	err        string
	limited    bool
	early      bool // the run was stopped before the CLI finished the turn
	resumed    bool // history came from a saved session rather than the transcript
}

func (s *Server) chat(w http.ResponseWriter, r *http.Request) {
	var req chatRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<20)).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "invalid_request_error", "invalid JSON body: "+err.Error())
		return
	}
	p, model, err := Route(req.Model)
	if err != nil {
		fail(w, http.StatusNotFound, "model_not_found", err.Error())
		return
	}
	pl, err := buildPlan(&req, p, model)
	if err != nil {
		var br *badRequest
		if errors.As(err, &br) {
			fail(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		} else {
			fail(w, http.StatusInternalServerError, "server_error", err.Error())
		}
		return
	}
	if len(pl.ignored) > 0 {
		sort.Strings(pl.ignored)
		w.Header().Set("X-SR-Ignored-Params", strings.Join(pl.ignored, ", "))
	}

	out := &responder{w: w, stream: req.Stream, includeUsage: req.StreamOptions.IncludeUsage, legacy: pl.legacy,
		model: req.Model, id: fmt.Sprintf("chatcmpl-%x", time.Now().UnixNano()), created: time.Now().Unix()}
	var choices []choice
	for i := 0; i < pl.n; i++ {
		c := s.complete(r.Context(), p, pl, req.Stream, func(text string) { out.delta(i, text) })
		if c.err != "" {
			out.fail(c)
			return
		}
		out.end(i, c)
		choices = append(choices, c)
	}
	out.finish(choices)
}

// complete produces one choice, moving to another account if the first one
// turns out to be at its limit before anything was sent.
func (s *Server) complete(ctx context.Context, p core.Provider, pl *plan, stream bool, emit func(string)) choice {
	// A saved session for this conversation lets the provider's cache cover
	// the history; without one the whole transcript is sent.
	var prev *savedSession
	if pl.prefix != nil {
		if e, ok := s.sessions().take(pl.prefix.String(), !p.ResumeForks()); ok {
			prev = &e
		}
	}
	tried := map[string]bool{}
	for {
		var acct core.Account
		var err error
		ok := false
		if prev != nil && !tried[prev.Account] {
			acct, ok = pool.Available(s.Store, p, prev.Account, core.Profile{}) // its cache is warm
		}
		if !ok {
			acct, err = pool.Pick(s.Store, p, core.Profile{}, tried, "--model", pl.req.Model)
		}
		if err != nil {
			if prev != nil && !p.ResumeForks() {
				s.sessions().put(pl.prefix.String(), *prev) // unused after all
			}
			var ex *pool.ErrExhausted
			return choice{err: err.Error(), limited: errors.As(err, &ex)}
		}
		tried[acct.Name] = true
		sent := false
		c := s.run(ctx, p, acct, pl, prev, func(text string) { sent = true; emit(text) })
		if c.limited {
			s.Store.UpdateUsage(acct.Provider, acct.Name, func(u *core.Usage) {
				pool.MarkLimited(p, u, []string{"--model", pl.req.Model}, time.Now(), 30*time.Minute)
			})
			if !sent || !stream { // the client has seen nothing of this choice yet
				continue
			}
		}
		if c.err != "" && prev != nil && !sent && ctx.Err() == nil {
			// The session would not continue; the transcript always works.
			s.sessions().drop(pl.prefix.String())
			s.forget(*prev)
			prev = nil
			delete(tried, acct.Name)
			continue
		}
		return c
	}
}

// run executes one headless completion under the account, continuing the
// saved session prev if there is one.
func (s *Server) run(ctx context.Context, p core.Provider, acct core.Account, pl *plan, prev *savedSession, emit func(string)) choice {
	index := s.sessions()
	tmp, err := os.MkdirTemp("", "sr-serve-")
	if err != nil {
		return choice{err: err.Error()}
	}
	defer os.RemoveAll(tmp)
	req := pl.req
	req.Dir, req.Tmp, req.Session = s.workDir(), tmp, newSessionID()
	if prev != nil {
		req.Prompt, req.Images, req.Resume = pl.tail, pl.tailImages, &prev.Session
	}
	defer s.Store.Lease(acct, core.Profile{})()
	l, parse, err := p.Headless(acct, req)
	if err != nil {
		return choice{err: err.Error()}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := l.Cmd(ctx)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return choice{err: err.Error()}
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return choice{err: fmt.Sprintf("starting %s: %v", l.Bin, err)}
	}

	c := choice{resumed: prev != nil}
	var text strings.Builder
	var saved *core.HeadlessSession
	f := &filter{stops: pl.stops, tools: pl.tools, holdAll: pl.jsonMode,
		emit: func(t string) { text.WriteString(t); emit(t) }}
	done := false
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 1<<16), 64<<20)
scan:
	for sc.Scan() {
		for _, ev := range parse(sc.Bytes()) {
			if done {
				continue // only draining now
			}
			if ev.Delta != "" && f.write(ev.Delta) {
				c.finish, done, c.early = "stop", true, true // stop sequence
			}
			if ev.Err != "" {
				c.err = ev.Err
			}
			if ev.Usage != nil {
				s.Store.SetWindows(acct.Provider, acct.Name, *ev.Usage)
			}
			if ev.Session != nil {
				saved = ev.Session
			}
			c.limited = c.limited || ev.Limited
			if ev.InputTokens+ev.OutputTokens > 0 {
				c.in, c.cached, c.out = ev.InputTokens, ev.CachedTokens, ev.OutputTokens
			}
			if ev.Done {
				done = true
				if ev.Err == "" {
					c.err, c.limited = "", false
				}
				if ev.Truncated {
					c.finish, c.early = "length", true
				}
			}
			if c.early {
				break scan
			}
			if done {
				// Let the CLI finish writing its session, within reason.
				stop := time.AfterFunc(10*time.Second, cancel)
				defer stop.Stop()
			}
		}
	}
	if c.early {
		cancel() // a stop sequence or a token cap ends the run before the CLI would
	}
	waitErr := cmd.Wait()
	if !done && c.err == "" {
		c.err = strings.TrimSpace(stderr.String())
		if c.err == "" {
			c.err = fmt.Sprintf("%s ended without a result (%v)", l.Bin, waitErr)
		}
	}
	// File the session under the conversation as it will come back, unless
	// the run was cut short or the session's state is otherwise in doubt.
	keep := func(c choice) {
		if saved != nil && saved.ID != "" && c.err == "" && !c.early && waitErr == nil && ctx.Err() == nil {
			s.forget(index.put(pl.replyKey(c).String(), savedSession{Provider: p.Name(), Account: acct.Name, Session: *saved})...)
			return
		}
		p.ForgetSession(req.Session)
		// A session continued in place is only still good if the account
		// refused the turn before it began.
		if saved != nil && saved.ID != req.Session && !(c.limited && prev != nil && saved.ID == prev.Session.ID) {
			p.ForgetSession(saved.ID)
		}
	}
	if c.err != "" {
		keep(c)
		return c
	}
	if body, ok := f.close(); ok {
		calls, err := parseCalls(body)
		if err != nil {
			// Not a usable call: hand the text back rather than lose it.
			f.emit(toolOpen + body)
		} else if c.finish != "length" {
			c.calls, c.finish = calls, "tool_calls"
			if pl.legacy {
				c.calls, c.finish = calls[:1], "function_call"
			}
		}
	}
	if c.finish == "" {
		c.finish = "stop"
	}
	c.text = text.String()
	keep(c)
	return c
}

func usageBody(choices []choice) map[string]any {
	var in, cached, out int
	for _, c := range choices {
		in, cached, out = in+c.in, cached+c.cached, out+c.out
	}
	return map[string]any{
		"prompt_tokens": in, "completion_tokens": out, "total_tokens": in + out,
		"prompt_tokens_details": map[string]any{"cached_tokens": cached},
	}
}

// responder writes either one JSON completion or an SSE stream of chunks.
type responder struct {
	w            http.ResponseWriter
	stream       bool
	includeUsage bool
	legacy       bool
	model        string
	id           string
	created      int64
	headers      bool         // stream headers sent
	opened       map[int]bool // choices whose role chunk was sent
}

func (o *responder) event(v any) {
	b, _ := json.Marshal(v)
	fmt.Fprintf(o.w, "data: %s\n\n", b)
	if f, ok := o.w.(http.Flusher); ok {
		f.Flush()
	}
}

func (o *responder) chunk(choices []any, usage any) {
	body := map[string]any{"id": o.id, "object": "chat.completion.chunk", "created": o.created,
		"model": o.model, "choices": choices}
	if o.includeUsage {
		body["usage"] = usage // null on every chunk but the last, as the API specifies
	}
	o.event(body)
}

func (o *responder) choiceChunk(i int, delta map[string]any, finish any) {
	o.chunk([]any{map[string]any{"index": i, "delta": delta, "logprobs": nil, "finish_reason": finish}}, nil)
}

// open sends the stream headers and the choice's opening role chunk.
func (o *responder) open(i int) {
	if !o.headers {
		o.headers = true
		h := o.w.Header()
		h.Set("Content-Type", "text/event-stream")
		h.Set("Cache-Control", "no-cache")
		h.Set("X-Accel-Buffering", "no")
		o.w.WriteHeader(http.StatusOK)
	}
	if o.opened == nil {
		o.opened = map[int]bool{}
	}
	if !o.opened[i] {
		o.opened[i] = true
		o.choiceChunk(i, map[string]any{"role": "assistant", "content": ""}, nil)
	}
}

// delta streams a piece of a choice's text.
func (o *responder) delta(i int, text string) {
	if !o.stream {
		return
	}
	o.open(i)
	o.choiceChunk(i, map[string]any{"content": text}, nil)
}

// end closes a successful choice in the stream.
func (o *responder) end(i int, c choice) {
	if !o.stream {
		return
	}
	o.open(i)
	if o.legacy && len(c.calls) > 0 {
		o.choiceChunk(i, map[string]any{"function_call": c.calls[0].Function}, nil)
	} else {
		for n, call := range c.calls {
			o.choiceChunk(i, map[string]any{"tool_calls": []any{map[string]any{
				"index": n, "id": call.ID, "type": "function", "function": call.Function,
			}}}, nil)
		}
	}
	o.choiceChunk(i, map[string]any{}, c.finish)
}

// fail reports a failed completion: as an HTTP error if nothing has been
// sent yet, otherwise as an error event in the stream.
func (o *responder) fail(c choice) {
	status, code := http.StatusBadGateway, "upstream_error"
	if c.limited {
		status, code = http.StatusTooManyRequests, "rate_limit_exceeded"
	}
	if !o.headers {
		fail(o.w, status, code, c.err)
		return
	}
	o.event(errorBody(code, c.err))
	fmt.Fprint(o.w, "data: [DONE]\n\n")
}

func (o *responder) message(c choice) map[string]any {
	msg := map[string]any{"role": "assistant", "content": c.text, "refusal": nil}
	if len(c.calls) > 0 {
		if c.text == "" {
			msg["content"] = nil
		}
		if o.legacy {
			msg["function_call"] = c.calls[0].Function
		} else {
			msg["tool_calls"] = c.calls
		}
	}
	return msg
}

func (o *responder) finish(choices []choice) {
	if o.stream {
		if o.includeUsage {
			o.chunk([]any{}, usageBody(choices))
		}
		fmt.Fprint(o.w, "data: [DONE]\n\n")
		if f, ok := o.w.(http.Flusher); ok {
			f.Flush()
		}
		return
	}
	out := []any{}
	for i, c := range choices {
		out = append(out, map[string]any{"index": i, "message": o.message(c), "logprobs": nil, "finish_reason": c.finish})
	}
	writeJSON(o.w, http.StatusOK, map[string]any{
		"id": o.id, "object": "chat.completion", "created": o.created, "model": o.model,
		"choices": out, "usage": usageBody(choices),
	})
}
