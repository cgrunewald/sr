package claude

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"sr/internal/core"
)

var sessionID = regexp.MustCompile("(?i)^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$")

type owner struct {
	AccountUUID string `json:"accountUuid"`
	OrgUUID     string `json:"organizationUuid"`
}

type transcript struct {
	owner
	hasTurns bool
	empty    bool // only true after reading a complete, valid file
}

// Read just enough metadata to identify a conversation. Claude also creates
// transcripts for local commands such as /status. A large or incomplete file
// with no visible turns in its prefix is inconclusive.
func inspectTranscript(path string) (t transcript) {
	f, err := os.Open(path)
	if err != nil {
		return t
	}
	defer f.Close()
	in := &io.LimitedReader{R: f, N: 512 << 10}
	dec := json.NewDecoder(in)
	for {
		var r struct {
			owner
			Type                                   string
			IsMeta, IsSidechain, IsAPIErrorMessage bool
			Message                                json.RawMessage
		}
		if err := dec.Decode(&r); err != nil {
			t.empty = err == io.EOF && in.N > 0 && !t.hasTurns
			return t
		}
		switch r.Type {
		case "session-owner":
			if t.AccountUUID == "" {
				t.owner = r.owner
			}
		case "user", "assistant":
			if r.IsSidechain || r.IsMeta || r.IsAPIErrorMessage {
				continue
			}
			var msg struct{ Model string }
			if json.Unmarshal(r.Message, &msg) == nil && msg.Model != "<synthetic>" {
				t.hasTurns = true
			}
		}
		if t.hasTurns && t.AccountUUID != "" {
			return t
		}
	}
}

// Only suggest another ID from this project. Never silently substitute it.
// Bound transcript reads even in projects with years of history.
func recentConversation(path string) string {
	dir := filepath.Dir(path)
	entries, _ := os.ReadDir(dir)
	type candidate struct {
		id       string
		modified time.Time
	}
	var candidates []candidate
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".jsonl")
		if !ok || !sessionID.MatchString(id) || entry.Name() == filepath.Base(path) || !entry.Type().IsRegular() {
			continue
		}
		if info, err := entry.Info(); err == nil {
			candidates = append(candidates, candidate{id, info.ModTime()})
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].modified.After(candidates[j].modified) })
	for _, c := range candidates[:min(len(candidates), 5)] {
		if inspectTranscript(filepath.Join(dir, c.id+".jsonl")).hasTurns {
			return c.id
		}
	}
	return ""
}

type resumeInfo struct {
	fork   bool
	notice string
}

func inspectResume(a core.Account, pr core.Profile, args []string) (info resumeInfo) {
	var id string
	var explicit bool
	for i, arg := range args {
		if arg == "--" {
			break
		}
		flag, value, eq := strings.Cut(arg, "=")
		switch flag {
		case "--fork-session", "--session-id":
			explicit = true
		case "--resume", "-r":
			if !eq && i+1 < len(args) {
				value = args[i+1]
			}
			id = value
		}
	}
	// Leave the picker and name-based resumes to Claude.
	if !sessionID.MatchString(id) {
		return info
	}
	files, _ := filepath.Glob(filepath.Join(configDir(), "projects", "*", id+".jsonl"))
	if len(files) != 1 {
		return info
	}
	t := inspectTranscript(files[0])
	if !explicit && t.AccountUUID != "" {
		file := stateFile(pr)
		if !a.Native {
			file = filepath.Join(accountDir(a, pr), ".claude.json")
		}
		var login struct{ OAuthAccount owner }
		b, _ := os.ReadFile(file)
		// A new managed login may have no recorded identity yet. Fork in
		// that case too, leaving the original transcript intact.
		info.fork = json.Unmarshal(b, &login) != nil || login.OAuthAccount != t.owner
	}
	if t.empty {
		info.notice = fmt.Sprintf("Claude session %s has no saved conversation turns.", id)
		if other := recentConversation(files[0]); other != "" {
			info.notice += " Another session in this project has messages. Try --resume " + other
		}
	} else if info.fork {
		info.notice = fmt.Sprintf("forking Claude session %s under %s (new session ID)", id, a.Name)
	}
	return info
}
