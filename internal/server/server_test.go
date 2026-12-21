package server

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"sr/internal/core"
	"sr/internal/fake"
	"sr/internal/store"
)

// echo: account a is rate limited; any other account echoes the prompt.
const echo = `
if [ "$FAKE_ACCOUNT" = a ]; then echo LIMIT; exit 1; fi
printf 'you said: '; cat; echo; echo DONE`

// say prints the given lines as the model's reply.
func say(lines ...string) string {
	return "cat >/dev/null\n" + "printf '%s\\n' '" + strings.Join(lines, "' '") + "' DONE"
}

func newServer(t *testing.T, script string) (*httptest.Server, *store.Store) {
	t.Helper()
	t.Setenv("SR_HOME", t.TempDir())
	core.Register(fake.Provider{HeadlessScript: script})
	st, err := store.Open()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"a", "b"} {
		if _, err := st.AddAccount(core.Account{Provider: "fake", Name: n}); err != nil {
			t.Fatal(err)
		}
	}
	ts := httptest.NewServer((&Server{Store: st, APIKey: "k"}).Handler())
	t.Cleanup(ts.Close)
	return ts, st
}

func post(t *testing.T, ts *httptest.Server, key, body string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", ts.URL+"/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

type completion struct {
	Choices []struct {
		Index        int
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Content   *string
			ToolCalls []struct {
				ID       string
				Type     string
				Function struct{ Name, Arguments string }
			} `json:"tool_calls"`
			FunctionCall *struct{ Name, Arguments string } `json:"function_call"`
		}
	}
	Usage struct {
		PromptTokens int `json:"prompt_tokens"`
		TotalTokens  int `json:"total_tokens"`
		Details      struct {
			Cached int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	}
}

// ask posts a non-streaming request and decodes a successful reply.
func ask(t *testing.T, ts *httptest.Server, body string) completion {
	t.Helper()
	resp, raw := post(t, ts, "k", body)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d: %s", resp.StatusCode, raw)
	}
	var c completion
	if err := json.Unmarshal([]byte(raw), &c); err != nil || len(c.Choices) == 0 {
		t.Fatalf("bad body %s", raw)
	}
	return c
}

func content(t *testing.T, c completion) string {
	t.Helper()
	if c.Choices[0].Message.Content == nil {
		t.Fatal("content is null")
	}
	return *c.Choices[0].Message.Content
}

func TestCompletionFailsOverToAnotherAccount(t *testing.T) {
	ts, st := newServer(t, echo)
	c := ask(t, ts, `{"model":"fake/default","messages":[{"role":"user","content":"hi"}]}`)
	if got := content(t, c); got != "you said: hi" || c.Choices[0].FinishReason != "stop" {
		t.Fatalf("content %q finish %q", got, c.Choices[0].FinishReason)
	}
	if c.Usage.TotalTokens != 5 || c.Usage.Details.Cached != 1 {
		t.Fatalf("usage %+v", c.Usage)
	}
	if !st.Usage("fake", "a").LimitedUntil.After(time.Now()) {
		t.Fatal("limited account was not benched")
	}
}

type chunk struct {
	Object  string
	Choices []struct {
		Index int
		Delta struct {
			Content   string
			ToolCalls []struct {
				Index    int
				ID       string
				Function struct{ Name, Arguments string }
			} `json:"tool_calls"`
		}
		FinishReason *string `json:"finish_reason"`
	}
	Usage *struct {
		TotalTokens int `json:"total_tokens"`
	}
}

func stream(t *testing.T, ts *httptest.Server, body string) []chunk {
	t.Helper()
	resp, raw := post(t, ts, "k", body)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("status %d type %q: %s", resp.StatusCode, resp.Header.Get("Content-Type"), raw)
	}
	events := strings.Split(strings.TrimSpace(raw), "\n\n")
	if events[len(events)-1] != "data: [DONE]" {
		t.Fatalf("stream does not end with [DONE]: %q", raw)
	}
	var out []chunk
	for _, e := range events[:len(events)-1] {
		var c chunk
		if err := json.Unmarshal([]byte(strings.TrimPrefix(e, "data: ")), &c); err != nil || c.Object != "chat.completion.chunk" {
			t.Fatalf("bad chunk %q", e)
		}
		out = append(out, c)
	}
	return out
}

func TestStreaming(t *testing.T) {
	ts, _ := newServer(t, echo)
	chunks := stream(t, ts, `{"model":"fake","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":[{"type":"text","text":"yo"}]}]}`)
	var text, finish string
	for _, c := range chunks[:len(chunks)-1] {
		if c.Usage != nil {
			t.Fatal("usage must be null before the final chunk")
		}
		text += c.Choices[0].Delta.Content
		if c.Choices[0].FinishReason != nil {
			finish = *c.Choices[0].FinishReason
		}
	}
	if text != "you said: yo" || finish != "stop" {
		t.Fatalf("text=%q finish=%q", text, finish)
	}
	last := chunks[len(chunks)-1]
	if len(last.Choices) != 0 || last.Usage == nil || last.Usage.TotalTokens != 5 {
		t.Fatalf("final usage chunk: %+v", last)
	}
}

const weatherTool = `"tools":[{"type":"function","function":{"name":"get_weather","description":"Weather","parameters":{"type":"object","properties":{"city":{"type":"string"}}}}}]`

func TestToolCalls(t *testing.T) {
	ts, _ := newServer(t, say(`Let me check.`, ``, `<tool_calls>[{"name":"get_weather","arguments":{"city":"Paris"}},{"name":"get_weather","arguments":{"city":"Rome"}}]</tool_calls>`))
	body := `{"model":"fake",` + weatherTool + `,"messages":[{"role":"user","content":"weather?"}]`

	c := ask(t, ts, body+`}`)
	ch := c.Choices[0]
	if ch.FinishReason != "tool_calls" || len(ch.Message.ToolCalls) != 2 {
		t.Fatalf("finish=%q calls=%+v", ch.FinishReason, ch.Message.ToolCalls)
	}
	call := ch.Message.ToolCalls[0]
	if call.Function.Name != "get_weather" || call.Function.Arguments != `{"city":"Paris"}` ||
		call.Type != "function" || !strings.HasPrefix(call.ID, "call_") || call.ID == ch.Message.ToolCalls[1].ID {
		t.Fatalf("call %+v", call)
	}
	if got := content(t, c); got != "Let me check." {
		t.Fatalf("text before the call: %q", got)
	}

	// Streaming: the block must never leak into content.
	var text, finish string
	var names []string
	for _, k := range stream(t, ts, body+`,"stream":true}`) {
		text += k.Choices[0].Delta.Content
		for _, tc := range k.Choices[0].Delta.ToolCalls {
			names = append(names, tc.Function.Name+tc.Function.Arguments)
		}
		if k.Choices[0].FinishReason != nil {
			finish = *k.Choices[0].FinishReason
		}
	}
	if text != "Let me check." || finish != "tool_calls" || len(names) != 2 || names[1] != `get_weather{"city":"Rome"}` {
		t.Fatalf("text=%q finish=%q calls=%q", text, finish, names)
	}
}

// The prompt the CLI receives must carry the tool definitions, the forced
// choice, and earlier tool calls and results.
func TestToolPromptAndHistory(t *testing.T) {
	ts, _ := newServer(t, `(printf '%s\n' "$FAKE_SYSTEM"; echo ---; cat) | tr '<' '('; echo; echo DONE`)
	c := ask(t, ts, `{"model":"fake",`+weatherTool+`,"tool_choice":{"type":"function","function":{"name":"get_weather"}},"parallel_tool_calls":false,"messages":[
		{"role":"system","content":"be brief"},
		{"role":"user","content":"weather in Paris?"},
		{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}]},
		{"role":"tool","tool_call_id":"call_1","content":"18C sunny"}]}`)
	got := content(t, c)
	for _, want := range []string{
		"be brief", `"name":"get_weather"`, `You must call the function "get_weather"`, "exactly one call",
		"User: weather in Paris?",
		`Assistant: <tool_calls>[{"name":"get_weather","arguments":{"city":"Paris"}}]</tool_calls>`,
		"Result of function call call_1:\n18C sunny",
	} {
		// The fake echoes the prompt with "<" as "(" so the echo is not
		// itself read as a tool call.
		if !strings.Contains(got, strings.ReplaceAll(want, "<", "(")) {
			t.Errorf("prompt is missing %q\n%s", want, got)
		}
	}
	// tool_choice none: the model is not told about tools at all.
	c = ask(t, ts, `{"model":"fake",`+weatherTool+`,"tool_choice":"none","messages":[{"role":"user","content":"hi"}]}`)
	if strings.Contains(content(t, c), "get_weather") {
		t.Fatal("tools were offered despite tool_choice none")
	}
}

func TestLegacyFunctionCall(t *testing.T) {
	ts, _ := newServer(t, say(`<tool_calls>[{"name":"f","arguments":{"x":1}}]</tool_calls>`))
	c := ask(t, ts, `{"model":"fake","functions":[{"name":"f","parameters":{}}],"messages":[{"role":"user","content":"go"}]}`)
	ch := c.Choices[0]
	if ch.FinishReason != "function_call" || ch.Message.FunctionCall == nil || ch.Message.FunctionCall.Name != "f" ||
		ch.Message.FunctionCall.Arguments != `{"x":1}` || ch.Message.Content != nil || len(ch.Message.ToolCalls) != 0 {
		t.Fatalf("got %+v", ch)
	}
}

func TestStopSequence(t *testing.T) {
	ts, _ := newServer(t, say(`one two STOP three`, `four`))
	body := `{"model":"fake","stop":["STOP","never"],"messages":[{"role":"user","content":"count"}]`
	c := ask(t, ts, body+`}`)
	if got := content(t, c); got != "one two " || c.Choices[0].FinishReason != "stop" {
		t.Fatalf("content %q", got)
	}
	var text string
	for _, k := range stream(t, ts, body+`,"stream":true}`) {
		text += k.Choices[0].Delta.Content
	}
	if text != "one two " {
		t.Fatalf("streamed %q", text)
	}
}

func TestMaxTokensAndN(t *testing.T) {
	ts, _ := newServer(t, `cat >/dev/null; echo "cap=$FAKE_MAX_TOKENS effort=$FAKE_EFFORT"; echo TRUNCATED`)
	c := ask(t, ts, `{"model":"fake","n":2,"max_completion_tokens":7,"reasoning_effort":"high","temperature":0.2,"seed":1,"messages":[{"role":"user","content":"x"}]}`)
	if len(c.Choices) != 2 || c.Choices[1].Index != 1 {
		t.Fatalf("choices %+v", c.Choices)
	}
	for _, ch := range c.Choices {
		if ch.FinishReason != "length" || *ch.Message.Content != "cap=7 effort=high" {
			t.Fatalf("choice %+v", ch)
		}
	}
	if c.Usage.TotalTokens != 10 {
		t.Fatalf("usage must sum both choices: %+v", c.Usage)
	}
	resp, _ := post(t, ts, "k", `{"model":"fake","temperature":0.2,"seed":1,"messages":[{"role":"user","content":"x"}]}`)
	if got := resp.Header.Get("X-SR-Ignored-Params"); got != "seed, temperature" {
		t.Fatalf("ignored params header %q", got)
	}
}

func TestJSONModes(t *testing.T) {
	ts, _ := newServer(t, "cat >/dev/null; echo '```json'; echo '{\"ok\": true}'; echo '```'; echo \"schema=$FAKE_SCHEMA\" >&2; echo DONE")
	c := ask(t, ts, `{"model":"fake","response_format":{"type":"json_object"},"messages":[{"role":"user","content":"x"}]}`)
	if got := content(t, c); got != `{"ok": true}` {
		t.Fatalf("code fence not removed: %q", got)
	}
	// Streaming JSON arrives clean too.
	var text string
	for _, k := range stream(t, ts, `{"model":"fake","stream":true,"response_format":{"type":"json_object"},"messages":[{"role":"user","content":"x"}]}`) {
		text += k.Choices[0].Delta.Content
	}
	if text != `{"ok": true}` {
		t.Fatalf("streamed %q", text)
	}

	ts, _ = newServer(t, `cat >/dev/null; printf '%s\n' "$FAKE_SCHEMA"; echo DONE`)
	c = ask(t, ts, `{"model":"fake","response_format":{"type":"json_schema","json_schema":{"name":"n","schema":{"type":"object"}}},"messages":[{"role":"user","content":"x"}]}`)
	if got := content(t, c); got != `{"type":"object"}` {
		t.Fatalf("schema not passed to the provider: %q", got)
	}
}

func TestImages(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	ts, _ := newServer(t, `printf 'images=%s prompt=' "$FAKE_IMAGES"; cat; echo; echo DONE`)
	body, _ := json.Marshal(map[string]any{"model": "fake", "messages": []any{map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "text", "text": "what is this?"},
		map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)}},
	}}}})
	c := ask(t, ts, string(body))
	if got := content(t, c); got != "images=1 prompt=what is this?\n[image 1]" {
		t.Fatalf("got %q", got)
	}
	resp, raw := post(t, ts, "k", `{"model":"fake","messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,aGVsbG8="}}]}]}`)
	if resp.StatusCode != 400 {
		t.Fatalf("non-image data accepted: %d %s", resp.StatusCode, raw)
	}
}

func TestAllAccountsLimitedIs429(t *testing.T) {
	ts, st := newServer(t, echo)
	for _, n := range []string{"b", "default"} {
		st.UpdateUsage("fake", n, func(u *core.Usage) { u.LimitedUntil = time.Now().Add(time.Hour) })
	}
	resp, body := post(t, ts, "k", `{"model":"fake","messages":[{"role":"user","content":"hi"}]}`)
	if resp.StatusCode != 429 || !strings.Contains(body, "rate_limit_exceeded") {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
}

func TestRejectsBadRequests(t *testing.T) {
	ts, _ := newServer(t, echo)
	for body, want := range map[string]int{
		`{"model":"nope","messages":[{"role":"user","content":"x"}]}`:                                                                                 404,
		`{"model":"fake","messages":[]}`:                                                                                                              400,
		`{"model":"fake","n":99,"messages":[{"role":"user","content":"x"}]}`:                                                                          400,
		`{"model":"fake","modalities":["text","audio"],"messages":[{"role":"user","content":"x"}]}`:                                                   400,
		`{"model":"fake","tool_choice":"sometimes","tools":[{"type":"function","function":{"name":"f"}}],"messages":[{"role":"user","content":"x"}]}`: 400,
	} {
		if resp, raw := post(t, ts, "k", body); resp.StatusCode != want {
			t.Errorf("%s: status %d, want %d (%s)", body, resp.StatusCode, want, raw)
		}
	}
	if resp, _ := post(t, ts, "wrong", `{}`); resp.StatusCode != 401 {
		t.Fatalf("bad key: status %d", resp.StatusCode)
	}
}

func TestModels(t *testing.T) {
	ts, _ := newServer(t, echo)
	get := func(path string) (int, string) {
		req, _ := http.NewRequest("GET", ts.URL+path, nil)
		req.Header.Set("Authorization", "Bearer k")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, body := get("/v1/models"); code != 200 || !strings.Contains(body, `"id":"fake/default"`) {
		t.Fatalf("list: %d %s", code, body)
	}
	if code, body := get("/v1/models/fake/default"); code != 200 || !strings.Contains(body, `"object":"model"`) {
		t.Fatalf("get: %d %s", code, body)
	}
	if code, _ := get("/v1/models/unknown"); code != 404 {
		t.Fatalf("unknown model: %d", code)
	}
}

func TestFilterHoldsBackPartialMarkers(t *testing.T) {
	var got []string
	f := &filter{stops: []string{"END"}, tools: true, emit: func(s string) { got = append(got, s) }}
	for _, piece := range []string{"abc E", "N", "x <tool", "_ca", "lls>[", `{"name":"f"}]`, "</tool_calls>"} {
		if f.write(piece) {
			t.Fatalf("stopped early at %q", piece)
		}
	}
	body, ok := f.close()
	if !ok || strings.Join(got, "") != "abc ENx" {
		t.Fatalf("emitted %q tool=%v", got, ok)
	}
	if calls, err := parseCalls(body); err != nil || len(calls) != 1 || calls[0].Function.Arguments != "{}" {
		t.Fatalf("calls %+v err %v", calls, err)
	}
}

func TestUsageEndpoint(t *testing.T) {
	ts, st := newServer(t, echo)
	resets := time.Now().Add(time.Hour).Truncate(time.Second)
	st.SetWindows("fake", "b", core.Usage{Plan: "pro", Windows: []core.Window{{Name: "5h", UsedPercent: 100, ResetsAt: resets}}})
	req, _ := http.NewRequest("GET", ts.URL+"/v1/usage", nil)
	req.Header.Set("Authorization", "Bearer k")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Data []struct {
			Provider, Account, Plan string
			Available               bool
			AvailableAt             *int64 `json:"available_at"`
			UpdatedAt               *int64 `json:"updated_at"`
			Windows                 []struct {
				Name        string
				UsedPercent float64 `json:"used_percent"`
				ResetsAt    *int64  `json:"resets_at"`
			}
		}
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || len(out.Data) != 3 {
		t.Fatalf("decode: %v, %d accounts", err, len(out.Data))
	}
	a, b := out.Data[0], out.Data[1]
	if a.Account != "a" || !a.Available || a.AvailableAt != nil || a.UpdatedAt != nil || a.Windows == nil || len(a.Windows) != 0 {
		t.Fatalf("account with no usage yet: %+v", a)
	}
	if b.Account != "b" || b.Available || b.AvailableAt == nil || *b.AvailableAt != resets.Unix() || b.Plan != "pro" ||
		b.UpdatedAt == nil || len(b.Windows) != 1 || b.Windows[0].UsedPercent != 100 || *b.Windows[0].ResetsAt != resets.Unix() {
		t.Fatalf("full account: %+v", b)
	}
	if resp, _ := http.Get(ts.URL + "/v1/usage"); resp.StatusCode != 401 {
		t.Fatalf("usage without a key: %d", resp.StatusCode)
	}
}
