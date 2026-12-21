package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"sr/internal/core"
)

// The API is stateless: every request carries its whole conversation. Sent
// to an agent CLI as one flattened prompt, that history can never match the
// provider's prompt cache, so each turn pays for all of it again. Instead,
// each completed turn leaves a saved CLI session behind, filed under a hash
// of the conversation as the client will send it back. The next request
// that extends that conversation resumes the session and sends only the new
// turn, and the provider reads the rest from its cache.
//
// The sessions are only an optimisation. A request whose history is not on
// file (another server, an edited message, an expired entry) is answered
// from the flattened transcript as before, and starts a new chain.

// sessionTTL is how long an unused session is kept. Provider caches expire
// well before this; past that point a session only saves a little fidelity.
const sessionTTL = 12 * time.Hour

// turn is one non-system message of a request.
type turn struct {
	role   string
	line   string // as written in a flattened transcript
	text   string
	images []core.Image
}

// convKey identifies a conversation prefix: the model, the system prompt
// and every turn so far.
type convKey [sha256.Size]byte

func newConvKey(provider, model, system string) convKey {
	return sha256.Sum256([]byte("sr-conv-1\x00" + provider + "\x00" + model + "\x00" + system))
}

func (k convKey) add(t turn) convKey {
	h := sha256.New()
	h.Write(k[:])
	line := strings.TrimSpace(t.line)
	fmt.Fprintf(h, "%d\x00%s", len(line), line)
	for _, img := range t.images {
		sum := sha256.Sum256(img.Data)
		h.Write(sum[:])
	}
	var out convKey
	h.Sum(out[:0])
	return out
}

func (k convKey) String() string { return hex.EncodeToString(k[:]) }

// assistantLine renders an assistant turn for a transcript. A reply sr
// produced and the same reply echoed back by the client render alike, which
// is what lets the next request find the session.
func assistantLine(text string, calls []toolCall) string {
	if len(calls) > 0 {
		text = strings.TrimSpace(text + "\n" + renderCalls(calls))
	}
	return "Assistant: " + text
}

// savedSession is a CLI session holding one conversation prefix.
type savedSession struct {
	Provider string               `json:"provider"`
	Account  string               `json:"account"` // whose cache holds it
	Session  core.HeadlessSession `json:"session"`
	Used     time.Time            `json:"used"`
}

// sessionIndex maps conversation keys to saved sessions, on disk so a
// restarted server keeps its warm conversations.
type sessionIndex struct {
	mu   sync.Mutex
	path string
	m    map[string]savedSession
}

func openSessionIndex(path string) *sessionIndex {
	x := &sessionIndex{path: path, m: map[string]savedSession{}}
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, &x.m)
	}
	return x
}

func (x *sessionIndex) save() {
	b, err := json.Marshal(x.m)
	if err != nil {
		return
	}
	tmp := x.path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, x.path)
	}
}

// take returns the session for the key. With claim set the entry is removed:
// the session is about to move on, so nobody else may continue it.
func (x *sessionIndex) take(key string, claim bool) (savedSession, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	e, ok := x.m[key]
	if !ok {
		return e, false
	}
	if claim {
		delete(x.m, key)
	} else {
		e.Used = time.Now()
		x.m[key] = e
	}
	x.save()
	return e, true
}

// put files a session and returns the ones that have gone unused too long,
// for the caller to delete.
func (x *sessionIndex) put(key string, e savedSession) (expired []savedSession) {
	x.mu.Lock()
	defer x.mu.Unlock()
	e.Used = time.Now()
	if old, ok := x.m[key]; ok && old.Session.ID != e.Session.ID {
		expired = append(expired, old) // the same turn answered twice
	}
	x.m[key] = e
	for k, v := range x.m {
		if e.Used.Sub(v.Used) > sessionTTL {
			expired = append(expired, v)
			delete(x.m, k)
		}
	}
	x.save()
	return expired
}

func (x *sessionIndex) drop(key string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	delete(x.m, key)
	x.save()
}

func newSessionID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80 // UUID v4
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// serveDir is where the server keeps its own state.
func (s *Server) serveDir() string { return filepath.Join(s.Store.Root, "serve") }

func (s *Server) sessions() *sessionIndex {
	s.once.Do(func() {
		os.MkdirAll(s.workDir(), 0o700)
		s.index = openSessionIndex(filepath.Join(s.serveDir(), "sessions.json"))
	})
	return s.index
}

// workDir is the directory every headless run starts in. It never changes:
// the CLIs file sessions by directory and name it in their prompts, so a
// different one would miss both the session and the cache.
func (s *Server) workDir() string { return filepath.Join(s.serveDir(), "cwd") }

func (s *Server) forget(sessions ...savedSession) {
	for _, e := range sessions {
		if p, ok := core.Lookup(e.Provider); ok {
			p.ForgetSession(e.Session.ID)
		}
	}
}
