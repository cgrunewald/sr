package server

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"sr/internal/core"
	"sr/internal/fake"
	"sr/internal/store"
)

// trace replies with how the run was started: the session it continues (or
// "new") and the prompt it was given.
const trace = `printf '%s|%s|' "${FAKE_RESUME:-new}" "$FAKE_SESSION"; cat | tr '\n' ' '; echo; echo DONE`

type traced struct{ resume, session, prompt string }

func newSessionServer(t *testing.T, p fake.Provider) *httptest.Server {
	t.Helper()
	t.Setenv("SR_HOME", t.TempDir())
	core.Register(p)
	st, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddAccount(core.Account{Provider: "fake", Name: "b"}); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer((&Server{Store: st, APIKey: "k"}).Handler())
	t.Cleanup(ts.Close)
	return ts
}

// turn sends the conversation and returns the reply and how it was run.
func sendTurn(t *testing.T, ts *httptest.Server, extra string, msgs ...string) (string, traced) {
	t.Helper()
	var ms []map[string]string
	for i, m := range msgs {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		ms = append(ms, map[string]string{"role": role, "content": m})
	}
	b, _ := json.Marshal(ms)
	reply := content(t, ask(t, ts, fmt.Sprintf(`{"model":"fake/default",%s"messages":%s}`, extra, b)))
	parts := strings.SplitN(reply, "|", 3)
	if len(parts) != 3 {
		t.Fatalf("reply %q", reply)
	}
	return reply, traced{parts[0], parts[1], strings.TrimSpace(parts[2])}
}

func TestNextTurnContinuesTheSavedSession(t *testing.T) {
	ts := newSessionServer(t, fake.Provider{HeadlessScript: trace})
	r1, t1 := sendTurn(t, ts, "", "hello")
	if t1.resume != "new" || t1.prompt != "hello" || t1.session == "" {
		t.Fatalf("first turn %+v", t1)
	}
	r2, t2 := sendTurn(t, ts, "", "hello", r1, "second")
	if t2.resume != t1.session || t2.prompt != "second" || t2.session == t1.session {
		t.Fatalf("second turn did not continue the first: %+v (first %+v)", t2, t1)
	}
	_, t3 := sendTurn(t, ts, "", "hello", r1, "second", r2, "third")
	if t3.resume != t2.session || t3.prompt != "third" {
		t.Fatalf("third turn %+v (second %+v)", t3, t2)
	}

	// Asking the second turn again starts from the same saved history.
	_, again := sendTurn(t, ts, "", "hello", r1, "second, reworded")
	if again.resume != t1.session || again.prompt != "second, reworded" {
		t.Fatalf("regenerated turn %+v", again)
	}
}

func TestChangedHistoryFallsBackToTheTranscript(t *testing.T) {
	ts := newSessionServer(t, fake.Provider{HeadlessScript: trace})
	r1, _ := sendTurn(t, ts, "", "hello")
	for name, msgs := range map[string][]string{
		"edited reply":    {"hello", r1 + " (edited)", "second"},
		"edited question": {"hello there", r1, "second"},
	} {
		_, tr := sendTurn(t, ts, "", msgs...)
		if tr.resume != "new" || !strings.Contains(tr.prompt, "Below is the conversation so far") ||
			!strings.Contains(tr.prompt, "User: second") {
			t.Errorf("%s: %+v", name, tr)
		}
	}
	// A different system prompt or model is a different conversation too.
	body := fmt.Sprintf(`{"model":"fake/default","messages":[{"role":"system","content":"be brief"},`+
		`{"role":"user","content":"hello"},{"role":"assistant","content":%q},{"role":"user","content":"second"}]}`, r1)
	if reply := content(t, ask(t, ts, body)); !strings.HasPrefix(reply, "new|") {
		t.Errorf("system prompt change resumed anyway: %q", reply)
	}
}

func TestAppendingSessionsAreContinuedOnlyOnce(t *testing.T) {
	ts := newSessionServer(t, fake.Provider{HeadlessScript: trace, Appends: true})
	r1, t1 := sendTurn(t, ts, "", "hello")
	_, t2 := sendTurn(t, ts, "", "hello", r1, "second")
	if t2.resume != t1.session {
		t.Fatalf("second turn %+v", t2)
	}
	// The session has moved past this point, so it cannot serve it again.
	_, again := sendTurn(t, ts, "", "hello", r1, "second")
	if again.resume != "new" {
		t.Fatalf("regenerated turn reused a session that had moved on: %+v", again)
	}
}

func TestCutShortRunsAreNotSaved(t *testing.T) {
	var mu sync.Mutex
	var forgotten []string
	ts := newSessionServer(t, fake.Provider{HeadlessScript: trace, Forgotten: func(id string) {
		mu.Lock()
		forgotten = append(forgotten, id)
		mu.Unlock()
	}})
	// The stop sequence cuts the reply, so the client's copy of it differs
	// from the session's.
	c := ask(t, ts, `{"model":"fake/default","stop":"lo","messages":[{"role":"user","content":"hello"}]}`)
	r1 := content(t, c)
	if strings.Contains(r1, "lo") {
		t.Fatalf("stop sequence not applied: %q", r1)
	}
	mu.Lock()
	n := len(forgotten)
	mu.Unlock()
	if n != 1 {
		t.Fatalf("forgot %d sessions, want the cut one", n)
	}
	_, t2 := sendTurn(t, ts, "", "hello", r1, "second")
	if t2.resume != "new" {
		t.Fatalf("continued a cut-short session: %+v", t2)
	}
}

func TestBrokenSessionFallsBackToTheTranscript(t *testing.T) {
	// Resuming fails outright; a fresh run works.
	script := `if [ -n "$FAKE_RESUME" ]; then echo "no such session" >&2; exit 1; fi; ` + trace
	ts := newSessionServer(t, fake.Provider{HeadlessScript: script})
	r1, _ := sendTurn(t, ts, "", "hello")
	_, t2 := sendTurn(t, ts, "", "hello", r1, "second")
	if t2.resume != "new" || !strings.Contains(t2.prompt, "User: second") {
		t.Fatalf("no fallback: %+v", t2)
	}
}

func TestToolCallRepliesAreFoundAgain(t *testing.T) {
	script := `if [ -n "$FAKE_RESUME" ]; then printf 'resumed: '; cat | tr '\n' ' '; echo; echo DONE; exit; fi
cat >/dev/null; echo '(tool_calls>[{"name":"look","arguments":{"q":"x"}}](/tool_calls>' | tr '(' '<'; echo DONE`
	ts := newSessionServer(t, fake.Provider{HeadlessScript: script})
	tools := `"tools":[{"type":"function","function":{"name":"look","parameters":{"type":"object"}}}],`
	c := ask(t, ts, `{"model":"fake/default",`+tools+`"messages":[{"role":"user","content":"find x"}]}`)
	calls := c.Choices[0].Message.ToolCalls
	if len(calls) != 1 {
		t.Fatalf("no tool call: %+v", c.Choices[0])
	}
	// The client echoes the call in its own JSON spelling and adds the result.
	body := fmt.Sprintf(`{"model":"fake/default",`+tools+`"messages":[{"role":"user","content":"find x"},`+
		`{"role":"assistant","content":null,"tool_calls":[{"id":%q,"type":"function","function":{"name":"look","arguments":%q}}]},`+
		`{"role":"tool","tool_call_id":%q,"content":"found it"}]}`, calls[0].ID, calls[0].Function.Arguments, calls[0].ID)
	reply := content(t, ask(t, ts, body))
	if !strings.HasPrefix(reply, "resumed: ") || !strings.Contains(reply, "found it") || strings.Contains(reply, "find x") {
		t.Fatalf("tool result did not continue the session: %q", reply)
	}
}
