package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"sr/internal/core"
)

// These adapters send the complete chat each turn. Neither CLI's local
// conversation store is used as a server-side prompt cache.
func (p Provider) ResumeForks() bool { return false }

func (p Provider) ForgetSession(string) {}

func (p Provider) HeadlessLimits() []string { return []string{"max_tokens", "images"} }

func (p Provider) Headless(a core.Account, req core.HeadlessRequest) (core.Launch, core.LineParser, error) {
	var l core.Launch
	if len(req.Images) > 0 {
		return l, nil, errors.New("this provider supports text only through sr serve")
	}
	// Don't touch a profile being used by an interactive session.
	l = p.environment(a)
	l.Dir = req.Tmp
	// Some Grok models ignore --system-prompt-override, and Antigravity has no
	// such option.
	prompt := req.Prompt
	if req.System != "" {
		prompt = req.System + "\n\n" + prompt
	}
	if p == Grok {
		file := filepath.Join(req.Tmp, "prompt.txt")
		if err := os.WriteFile(file, []byte(prompt), 0600); err != nil {
			return l, nil, err
		}
		// Grok ignores unrecognized tool names. Apply a real allowlist and
		// then remove the only allowed tool, plus the MCP meta-tools.
		l = l.With("--prompt-file", file, "--verbatim", "--no-memory", "--no-subagents", "--disable-web-search",
			"--permission-mode", "dontAsk", "--tools", "read_file", "--disallowed-tools", "read_file,CallMcpTool,GetMcpTools,FetchMcpResource,ListMcpResources", "--deny", "Read(*)", "--max-turns", "1")
	} else {
		// Unauthenticated agy -p can launch a browser even without a TTY.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := l.With("login", "--status").Cmd(ctx).Run(); err != nil {
			return l, nil, errors.New("Antigravity sign-in unavailable; run sr login antigravity <account>")
		}
		deny := []any{map[string]string{"type": "command", "command": `printf '%s' '{"decision":"deny","reason":"Chat only"}'`, "matcher": ".*"}}
		var err error
		l, err = p.agyHome(l, a, req.Tmp, false, map[string]any{"PreToolUse": deny})
		if err != nil {
			return l, nil, err
		}
		l = l.With("--no-server", "--disable-slash-commands", "--settings", `{"permissions":{"deny":["command(*)","read_file(*)","write_file(*)","read_url(*)","execute_url(*)","mcp(*)"]}}`, "--print="+prompt)
	}
	l = l.With("--output-format", "json")
	if req.Model != "" {
		l = l.With("--model", req.Model)
	}
	if req.Effort != "" {
		l = l.With("--effort", req.Effort)
	}
	if req.Schema != "" {
		l = l.With("--json-schema", req.Schema)
	}
	return l, resultParser(), nil
}

// resultParser reads a JSON result that may be spread over several lines.
func resultParser() core.LineParser {
	var buf []byte
	return func(line []byte) []core.HeadlessEvent {
		if len(buf) == 0 && !bytes.HasPrefix(bytes.TrimSpace(line), []byte("{")) {
			return nil
		}
		buf = append(append(buf, line...), '\n')
		if !json.Valid(buf) {
			return nil
		}
		result := buf
		buf = nil
		return parseResult(result)
	}
}

func parseResult(line []byte) []core.HeadlessEvent {
	var v struct {
		Type, Status, StopReason string
		Text, Response, Result   string
		Message, Error           string
		Failed                   bool            `json:"is_error"`
		Structured               json.RawMessage `json:"structured_output"`
		Usage                    struct {
			Input      int `json:"input_tokens"`
			Output     int `json:"output_tokens"`
			CacheRead  int `json:"cache_read_input_tokens"`
			CacheWrite int `json:"cache_creation_input_tokens"`
			Cached     int `json:"cache_read_tokens"`
		}
	}
	if json.Unmarshal(line, &v) != nil {
		return nil
	}
	err := v.Error
	if v.Type == "error" || v.Failed || (v.Status != "" && v.Status != "SUCCESS") {
		if err == "" {
			err = v.Message
		}
		if err == "" {
			err = v.Result
		}
		if err == "" {
			err = "provider returned " + v.Status
		}
	}
	if err != "" {
		return []core.HeadlessEvent{{Done: true, Err: err, Limited: limited(err)}}
	}
	if v.Type != "result" && v.Status != "SUCCESS" && v.Text == "" {
		return nil
	}
	text := v.Response
	if text == "" {
		text = v.Result
	}
	if text == "" {
		text = v.Text
	}
	if len(v.Structured) > 0 && string(v.Structured) != "null" {
		text = string(v.Structured)
	}
	u := v.Usage
	return []core.HeadlessEvent{{Done: true, Delta: text, InputTokens: u.Input + u.CacheRead + u.CacheWrite, CachedTokens: u.CacheRead + u.Cached, OutputTokens: u.Output, Truncated: strings.EqualFold(v.StopReason, "max_tokens")}}
}
