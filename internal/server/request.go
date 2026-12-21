package server

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"sr/internal/core"
)

// chatRequest is the OpenAI chat completions request body.
type chatRequest struct {
	Model         string    `json:"model"`
	Messages      []message `json:"messages"`
	Stream        bool      `json:"stream"`
	StreamOptions struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options"`
	N                   *int            `json:"n"`
	Stop                json.RawMessage `json:"stop"`
	MaxTokens           *int            `json:"max_tokens"`
	MaxCompletionTokens *int            `json:"max_completion_tokens"`
	ReasoningEffort     string          `json:"reasoning_effort"`
	Tools               []tool          `json:"tools"`
	ToolChoice          json.RawMessage `json:"tool_choice"`
	ParallelToolCalls   *bool           `json:"parallel_tool_calls"`
	Functions           []function      `json:"functions"`     // legacy
	FunctionCall        json.RawMessage `json:"function_call"` // legacy
	ResponseFormat      *struct {
		Type       string `json:"type"`
		JSONSchema *struct {
			Schema json.RawMessage `json:"schema"`
		} `json:"json_schema"`
	} `json:"response_format"`
	Modalities []string        `json:"modalities"`
	Audio      json.RawMessage `json:"audio"`

	// Sampling controls the agent CLIs do not expose.
	Temperature      *float64        `json:"temperature"`
	TopP             *float64        `json:"top_p"`
	PresencePenalty  *float64        `json:"presence_penalty"`
	FrequencyPenalty *float64        `json:"frequency_penalty"`
	Seed             *int            `json:"seed"`
	Logprobs         *bool           `json:"logprobs"`
	TopLogprobs      *int            `json:"top_logprobs"`
	LogitBias        json.RawMessage `json:"logit_bias"`
}

type function struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type tool struct {
	Type     string   `json:"type"`
	Function function `json:"function"`
}

type callFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type toolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function callFunction `json:"function"`
}

type message struct {
	Role         string          `json:"role"`
	Content      json.RawMessage `json:"content"`
	Name         string          `json:"name"`
	ToolCalls    []toolCall      `json:"tool_calls"`
	ToolCallID   string          `json:"tool_call_id"`
	FunctionCall *callFunction   `json:"function_call"` // legacy
}

// badRequest is an error the client caused.
type badRequest struct{ msg string }

func (e *badRequest) Error() string { return e.msg }

func bad(format string, a ...any) error { return &badRequest{fmt.Sprintf(format, a...)} }

// plan is a chat request translated into what one headless run needs.
type plan struct {
	req      core.HeadlessRequest
	n        int
	stops    []string
	tools    bool // the model may reply with a tool call block
	legacy   bool // reply in the legacy function_call shape
	jsonMode bool // the reply must be one JSON value
	ignored  []string

	// For continuing a saved session instead of resending the transcript.
	prefix     *convKey     // the conversation up to its last assistant turn
	tail       string       // the turns after that, as the next prompt
	tailImages []core.Image // their images
	end        convKey      // the whole conversation
}

// replyKey is the conversation once the client has appended this reply.
func (pl *plan) replyKey(c choice) convKey {
	return pl.end.add(turn{role: "assistant", line: assistantLine(c.text, c.calls)})
}

const (
	maxImageBytes = 20 << 20
	maxChoices    = 8
)

var imageClient = &http.Client{Timeout: 30 * time.Second}

// loadImage resolves an image_url (a data: URL or an http(s) URL).
func loadImage(raw string) (core.Image, error) {
	var data []byte
	mediaType := ""
	if rest, ok := strings.CutPrefix(raw, "data:"); ok {
		meta, payload, found := strings.Cut(rest, ",")
		if !found || !strings.HasSuffix(meta, ";base64") {
			return core.Image{}, bad("image data URLs must be base64 encoded")
		}
		var err error
		if data, err = base64.StdEncoding.DecodeString(payload); err != nil {
			return core.Image{}, bad("invalid base64 image data")
		}
		mediaType = strings.TrimSuffix(meta, ";base64")
	} else {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return core.Image{}, bad("image_url must be an http(s) or data: URL")
		}
		resp, err := imageClient.Get(raw)
		if err != nil {
			return core.Image{}, bad("fetching image: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return core.Image{}, bad("fetching image: HTTP %d", resp.StatusCode)
		}
		if data, err = io.ReadAll(io.LimitReader(resp.Body, maxImageBytes+1)); err != nil {
			return core.Image{}, bad("fetching image: %v", err)
		}
	}
	if len(data) > maxImageBytes {
		return core.Image{}, bad("image is larger than %d MB", maxImageBytes>>20)
	}
	switch sniffed := http.DetectContentType(data); sniffed {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		mediaType = sniffed
	default:
		return core.Image{}, bad("unsupported image type %q (use PNG, JPEG, GIF or WebP)", mediaType)
	}
	return core.Image{MediaType: mediaType, Data: data}, nil
}

// text returns the message text. Images are appended to imgs and referenced
// in the text as "[image N]".
func (m message) text(imgs *[]core.Image) (string, error) {
	if len(m.Content) == 0 || string(m.Content) == "null" {
		return "", nil
	}
	var s string
	if json.Unmarshal(m.Content, &s) == nil {
		return s, nil
	}
	var parts []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		Refusal  string `json:"refusal"`
		ImageURL struct {
			URL string `json:"url"`
		} `json:"image_url"`
	}
	if err := json.Unmarshal(m.Content, &parts); err != nil {
		return "", bad("message content must be a string or an array of parts")
	}
	var out []string
	for _, p := range parts {
		switch p.Type {
		case "text":
			out = append(out, p.Text)
		case "refusal":
			out = append(out, p.Refusal)
		case "image_url":
			img, err := loadImage(p.ImageURL.URL)
			if err != nil {
				return "", err
			}
			*imgs = append(*imgs, img)
			out = append(out, fmt.Sprintf("[image %d]", len(*imgs)))
		default:
			return "", bad("content part type %q is not supported", p.Type)
		}
	}
	return strings.Join(out, "\n"), nil
}

const toolOpen, toolClose = "<tool_calls>", "</tool_calls>"

// toolPrompt describes the callable functions and the reply format that
// stands in for native function calling.
func toolPrompt(fns []function, parallel bool, must string) string {
	var sb strings.Builder
	sb.WriteString("# Functions\n\nYou can call the functions below. The user's application runs them, not you, " +
		"and sends you the results in the next turn.\n\n<functions>\n")
	for _, f := range fns {
		b, _ := json.Marshal(f)
		sb.Write(b)
		sb.WriteByte('\n')
	}
	sb.WriteString("</functions>\n\nTo call a function, end your reply with exactly this block and write nothing after it:\n" +
		toolOpen + `[{"name": "function_name", "arguments": {"parameter": "value"}}]` + toolClose + "\n" +
		"The block holds a JSON array, and each arguments value must match that function's parameters schema. ")
	if parallel {
		sb.WriteString("You may put several calls in the array.")
	} else {
		sb.WriteString("Put exactly one call in the array.")
	}
	switch must {
	case "":
		sb.WriteString(" If no function is needed, reply normally without the block.")
	case "*":
		sb.WriteString(" You must call a function in this reply.")
	default:
		fmt.Fprintf(&sb, " You must call the function %q in this reply.", must)
	}
	return sb.String()
}

// toolChoice interprets tool_choice (or the legacy function_call): whether
// tools are offered, and which call is mandatory ("" none, "*" any).
func toolChoice(raw json.RawMessage) (offer bool, must string, err error) {
	if len(raw) == 0 || string(raw) == "null" {
		return true, "", nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		switch s {
		case "auto":
			return true, "", nil
		case "none":
			return false, "", nil
		case "required":
			return true, "*", nil
		}
		return false, "", bad("invalid tool_choice %q", s)
	}
	var obj struct {
		Name     string `json:"name"` // legacy function_call form
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if json.Unmarshal(raw, &obj) != nil || obj.Name+obj.Function.Name == "" {
		return false, "", bad("invalid tool_choice")
	}
	return true, obj.Name + obj.Function.Name, nil
}

// renderCalls writes tool calls the way the model is told to write them.
func renderCalls(calls []toolCall) string {
	type call struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	var out []call
	for _, c := range calls {
		args := json.RawMessage(c.Function.Arguments)
		if !json.Valid(args) {
			args, _ = json.Marshal(c.Function.Arguments)
		}
		out = append(out, call{c.Function.Name, args})
	}
	b, _ := json.Marshal(out)
	return toolOpen + string(b) + toolClose
}

func newCallID() string {
	b := make([]byte, 12)
	rand.Read(b)
	return "call_" + hex.EncodeToString(b)
}

// parseCalls reads the body of a tool call block.
func parseCalls(raw string) ([]toolCall, error) {
	raw = strings.TrimSpace(raw)
	if i := strings.Index(raw, toolClose); i >= 0 {
		raw = raw[:i]
	}
	raw = stripFences(raw)
	type call struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	var calls []call
	if err := json.Unmarshal([]byte(raw), &calls); err != nil {
		var one call
		if json.Unmarshal([]byte(raw), &one) != nil {
			return nil, err
		}
		calls = []call{one}
	}
	var out []toolCall
	for _, c := range calls {
		if c.Name == "" {
			return nil, errors.New("tool call without a name")
		}
		args := string(bytes.TrimSpace(c.Arguments))
		var asString string
		switch {
		case args == "" || args == "null":
			args = "{}"
		case json.Unmarshal(c.Arguments, &asString) == nil:
			args = asString // the model double-encoded the arguments
		}
		out = append(out, toolCall{ID: newCallID(), Type: "function", Function: callFunction{c.Name, args}})
	}
	if len(out) == 0 {
		return nil, errors.New("empty tool call block")
	}
	return out, nil
}

// stripFences removes a Markdown code fence wrapped around the whole text.
func stripFences(s string) string {
	t := strings.TrimSpace(s)
	if !strings.HasPrefix(t, "```") || !strings.HasSuffix(t, "```") || len(t) < 6 {
		return t
	}
	t = strings.TrimSuffix(t[3:], "```")
	if nl := strings.IndexByte(t, '\n'); nl >= 0 && !strings.ContainsAny(t[:nl], "{[\"") {
		t = t[nl+1:] // drop the language tag
	}
	return strings.TrimSpace(t)
}

// buildPlan validates the request and flattens it into one prompt. The agent
// CLIs take a single prompt, so earlier turns are written out as a transcript.
func buildPlan(r *chatRequest, p core.Provider, model string) (*plan, error) {
	pl := &plan{n: 1}
	if len(r.Messages) == 0 {
		return nil, bad("messages is required")
	}
	if r.N != nil {
		if *r.N < 1 || *r.N > maxChoices {
			return nil, bad("n must be between 1 and %d", maxChoices)
		}
		pl.n = *r.N
	}
	for _, m := range r.Modalities {
		if m != "text" {
			return nil, bad("modality %q is not supported", m)
		}
	}
	if len(r.Audio) > 0 && string(r.Audio) != "null" {
		return nil, bad("audio output is not supported")
	}

	// Stop sequences.
	if len(r.Stop) > 0 && string(r.Stop) != "null" {
		var one string
		if json.Unmarshal(r.Stop, &one) == nil {
			pl.stops = []string{one}
		} else if json.Unmarshal(r.Stop, &pl.stops) != nil {
			return nil, bad("stop must be a string or an array of strings")
		}
		var kept []string
		for _, s := range pl.stops {
			if s != "" {
				kept = append(kept, s)
			}
		}
		pl.stops = kept
	}

	// Tools, including the legacy functions form.
	fns, choice := []function{}, r.ToolChoice
	for _, t := range r.Tools {
		if t.Type != "" && t.Type != "function" {
			return nil, bad("tool type %q is not supported", t.Type)
		}
		fns = append(fns, t.Function)
	}
	if len(fns) == 0 && len(r.Functions) > 0 {
		fns, choice, pl.legacy = r.Functions, r.FunctionCall, true
	}
	var system []string
	var toolSection string
	if len(fns) > 0 {
		offer, must, err := toolChoice(choice)
		if err != nil {
			return nil, err
		}
		if offer {
			parallel := !pl.legacy && (r.ParallelToolCalls == nil || *r.ParallelToolCalls)
			pl.tools, toolSection = true, toolPrompt(fns, parallel, must)
		}
	}

	// Messages.
	var turns []turn
	for _, m := range r.Messages {
		seen := len(pl.req.Images)
		text, err := m.text(&pl.req.Images)
		if err != nil {
			return nil, err
		}
		t := turn{role: m.Role, text: text, images: pl.req.Images[seen:]}
		switch m.Role {
		case "system", "developer":
			system = append(system, text)
			continue
		case "user":
			t.line = "User: " + text
		case "assistant":
			calls := m.ToolCalls
			if m.FunctionCall != nil {
				calls = append(calls, toolCall{Function: *m.FunctionCall})
			}
			t.line = assistantLine(text, calls)
		case "tool":
			t.line = fmt.Sprintf("Result of function call %s:\n%s", m.ToolCallID, text)
		case "function":
			t.line = fmt.Sprintf("Result of function %s:\n%s", m.Name, text)
		default:
			return nil, bad("message role %q is not supported", m.Role)
		}
		turns = append(turns, t)
	}
	if len(turns) == 0 {
		return nil, bad("messages must include at least one non-system message")
	}
	if len(turns) == 1 && turns[0].role == "user" {
		pl.req.Prompt = turns[0].text
	} else {
		lines := make([]string, len(turns))
		for i, t := range turns {
			lines[i] = t.line
		}
		pl.req.Prompt = "Below is the conversation so far. Write the assistant's next reply only.\n\n" +
			strings.Join(lines, "\n\n")
	}

	// Output format.
	if f := r.ResponseFormat; f != nil {
		switch f.Type {
		case "", "text":
		case "json_object":
			pl.jsonMode = true
			system = append(system, "Reply with a single valid JSON object and nothing else. Do not use code fences.")
		case "json_schema":
			if f.JSONSchema == nil || !json.Valid(f.JSONSchema.Schema) || len(f.JSONSchema.Schema) == 0 {
				return nil, bad("response_format.json_schema.schema is required")
			}
			pl.jsonMode = true
			system = append(system, "Reply with a single JSON value that conforms to this JSON Schema, and nothing "+
				"else. Do not use code fences.\n"+string(f.JSONSchema.Schema))
			if !pl.tools { // enforcement would rule out a tool call block
				pl.req.Schema = string(f.JSONSchema.Schema)
			}
		default:
			return nil, bad("response_format type %q is not supported", f.Type)
		}
	}
	if toolSection != "" {
		system = append(system, toolSection)
	}
	pl.req.System = strings.Join(system, "\n\n")
	pl.req.Model = model

	// Where a saved session could take over: after the last assistant turn,
	// provided something follows it.
	pl.end = newConvKey(p.Name(), model, pl.req.System)
	var tail []string
	for i, t := range turns {
		pl.end = pl.end.add(t)
		if t.role == "assistant" {
			pl.prefix, tail, pl.tailImages = nil, nil, nil
			if i < len(turns)-1 {
				k := pl.end
				pl.prefix = &k
			}
			continue
		}
		if t.role == "user" {
			tail = append(tail, t.text)
		} else {
			tail = append(tail, t.line)
		}
		pl.tailImages = append(pl.tailImages, t.images...)
	}
	pl.tail = strings.Join(tail, "\n\n")
	pl.req.Effort = r.ReasoningEffort
	switch {
	case r.MaxCompletionTokens != nil:
		pl.req.MaxTokens = *r.MaxCompletionTokens
	case r.MaxTokens != nil:
		pl.req.MaxTokens = *r.MaxTokens
	}
	if pl.req.MaxTokens < 0 {
		return nil, bad("max_tokens must be positive")
	}

	// Parameters that cannot be honoured are reported, not rejected.
	for name, set := range map[string]bool{
		"temperature": r.Temperature != nil, "top_p": r.TopP != nil, "presence_penalty": r.PresencePenalty != nil,
		"frequency_penalty": r.FrequencyPenalty != nil, "seed": r.Seed != nil,
		"logprobs": r.Logprobs != nil && *r.Logprobs, "top_logprobs": r.TopLogprobs != nil,
		"logit_bias": len(r.LogitBias) > 0 && string(r.LogitBias) != "null" && string(r.LogitBias) != "{}",
	} {
		if set {
			pl.ignored = append(pl.ignored, name)
		}
	}
	for _, name := range p.HeadlessLimits() {
		if name == "images" && len(pl.req.Images) != 0 {
			return nil, bad("%s supports text only through sr serve", p.Name())
		}
		if name == "max_tokens" && pl.req.MaxTokens > 0 {
			pl.ignored = append(pl.ignored, name)
			pl.req.MaxTokens = 0
		}
	}
	return pl, nil
}

// filter sits between the model's text and the client. It cuts the reply at
// a stop sequence, diverts a tool call block, and (in JSON mode) holds
// everything back so the reply can be cleaned up before it is sent.
type filter struct {
	stops   []string
	tools   bool
	holdAll bool
	emit    func(string)

	pending string
	inTool  bool
	tool    strings.Builder
	stopped bool
}

// write feeds model text through the filter; it returns true once a stop
// sequence has been reached and generation should end.
func (f *filter) write(s string) bool {
	if f.stopped {
		return true
	}
	if f.inTool {
		f.tool.WriteString(s)
		return false
	}
	f.pending += s
	cut, isTool := -1, false
	for _, stop := range f.stops {
		if i := strings.Index(f.pending, stop); i >= 0 && (cut < 0 || i < cut) {
			cut = i
		}
	}
	if f.tools {
		if i := strings.Index(f.pending, toolOpen); i >= 0 && (cut < 0 || i < cut) {
			cut, isTool = i, true
		}
	}
	switch {
	case cut >= 0 && isTool:
		f.flush(strings.TrimRight(f.pending[:cut], " \t\r\n"))
		f.tool.WriteString(f.pending[cut+len(toolOpen):])
		f.pending, f.inTool = "", true
	case cut >= 0:
		f.flush(f.pending[:cut])
		f.pending, f.stopped = "", true
		return true
	case !f.holdAll:
		// Keep back a tail that could be the start of a marker.
		hold := 0
		markers := f.stops
		if f.tools {
			markers = append(append([]string{}, f.stops...), toolOpen)
		}
		for _, m := range markers {
			for n := min(len(m)-1, len(f.pending)); n > hold; n-- {
				if strings.HasSuffix(f.pending, m[:n]) {
					hold = n
					break
				}
			}
		}
		// Whitespace before a tool block is not part of the reply.
		if f.tools {
			trimmed := strings.TrimRight(f.pending[:len(f.pending)-hold], " \t\r\n")
			hold = len(f.pending) - len(trimmed)
		}
		f.flush(f.pending[:len(f.pending)-hold])
		f.pending = f.pending[len(f.pending)-hold:]
	}
	return false
}

// flush sends text to the client. In JSON mode it only happens once, with
// the whole reply, so a code fence around it can be removed.
func (f *filter) flush(s string) {
	if f.holdAll {
		s = stripFences(s)
	}
	if s != "" {
		f.emit(s)
	}
}

// close ends the reply. It returns the body of a tool call block if the
// model wrote one.
func (f *filter) close() (toolBody string, hasTool bool) {
	if f.inTool {
		return f.tool.String(), true
	}
	if !f.stopped {
		f.flush(f.pending)
		f.pending = ""
	}
	return "", false
}
