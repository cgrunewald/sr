package claude

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"sr/internal/core"
)

func TestEmptyResumeSuggestsSameProjectWithoutChangingID(t *testing.T) {
	base := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", base)
	const empty = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	const other = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	const unrelated = "cccccccc-cccc-cccc-cccc-cccccccccccc"
	write := func(project, id, data string) {
		t.Helper()
		dir := filepath.Join(base, "projects", project)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const header = `{"type":"session-owner","accountUuid":"first","organizationUuid":"org"}` + "\n"
	const turn = `{"type":"user","message":{"content":"hello"}}`
	write("current", empty, header+`{"type":"attachment"}
{"type":"system","subtype":"local_command"}
{"type":"assistant","message":{"model":"<synthetic>"}}
{"type":"user","isMeta":true}
{"type":"assistant","isSidechain":true}
{"type":"assistant","isApiErrorMessage":true}
{"type":"cost-state"}`)
	write("different", unrelated, header+turn)
	a := core.Account{Name: "work", Home: t.TempDir()}
	args := []string{"--allow-dangerously-skip-permissions", "--resume", empty}
	if got := inspectResume(a, core.Profile{}, args); !got.fork || !strings.Contains(got.notice, "no saved conversation turns") || strings.Contains(got.notice, unrelated) {
		t.Fatalf("empty session: %+v", got)
	}
	write("current", other, header+turn)
	l, err := (Provider{}).Interactive(a, &core.Session{}, args, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(l.Notice, "--resume "+other) || !reflect.DeepEqual(l.Args[2:], append([]string{"--fork-session"}, args...)) {
		t.Fatalf("notice %q, args %v", l.Notice, l.Args[2:])
	}
	full := inspectResume(a, core.Profile{}, []string{"-r", other})
	if !full.fork || !strings.Contains(full.notice, "forking Claude session "+other) {
		t.Fatalf("real session: %+v", full)
	}
}

func TestTranscriptDoesNotMistakePartialReadForEmpty(t *testing.T) {
	const ownerLine = `{"type":"session-owner","accountUuid":"first"}` + "\n"
	for name, input := range map[string]string{
		"truncated": `{"type":"user",`,
		"large": `{"type":"attachment","data":"` + strings.Repeat("a", 600<<10) + `"}
{"type":"user"}`,
		"large record": `{"type":"attachment","data":"` + strings.Repeat("x", 100<<10) + `"}
{"type":"assistant","message":{"model":"opus"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "session.jsonl")
			if err := os.WriteFile(path, []byte(ownerLine+input), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := inspectTranscript(path); got.empty || got.AccountUUID != "first" || got.hasTurns != (name == "large record") {
				t.Fatalf("unexpected scan: %+v", got)
			}
		})
	}
}
