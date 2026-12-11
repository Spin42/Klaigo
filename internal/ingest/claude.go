package ingest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/klaigo/klaigo/internal/store"
)

// Claude reads Claude Code transcripts: <config>/projects/<dir>/<session>.jsonl.
type Claude struct{}

func (Claude) Harness() string { return "claude" }

func ClaudeDir() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".claude")
}

func (Claude) Available() bool {
	_, err := os.Stat(filepath.Join(ClaudeDir(), "projects"))
	return err == nil
}

type claudeLine struct {
	Type        string          `json:"type"`
	Subtype     string          `json:"subtype"`
	Timestamp   string          `json:"timestamp"`
	SessionID   string          `json:"sessionId"`
	UUID        string          `json:"uuid"`
	Cwd         string          `json:"cwd"`
	IsSidechain bool            `json:"isSidechain"`
	IsMeta      bool            `json:"isMeta"`
	Origin      json.RawMessage `json:"origin"`
	TurnOrigin  json.RawMessage `json:"turnOrigin"`
	DurationMs  int64           `json:"durationMs"`
	Message     *struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

func (c Claude) Ingest(st *store.Store) (Stats, error) {
	var total Stats
	files, _ := filepath.Glob(filepath.Join(ClaudeDir(), "projects", "*", "*.jsonl"))
	dirCache := map[string]string{}
	for _, f := range files {
		var s Stats
		changed, err := jsonlFile(st, "claude:"+f, f, func(b []byte) error {
			var l claudeLine
			if json.Unmarshal(b, &l) != nil || l.SessionID == "" {
				return nil
			}
			t, ok := parseTime(l.Timestamp)
			if !ok {
				return nil
			}
			kind := ClaudeKind(&l)
			if kind == "" && !(l.Type == "system" && l.Subtype == "turn_duration") {
				return nil
			}
			dir, ok := dirCache[l.Cwd]
			if !ok {
				dir = store.GitRoot(l.Cwd)
				dirCache[l.Cwd] = dir
			}
			if err := st.TouchSession("claude", l.SessionID, dir, t); err != nil {
				return err
			}
			switch {
			case l.Type == "system":
				s.Turns++
				return st.Turn("claude", l.UUID, l.SessionID, t, time.Duration(l.DurationMs)*time.Millisecond)
			case kind == "human":
				s.Human++
			default:
				s.Agent++
			}
			return st.Message("claude", l.UUID, l.SessionID, t, kind)
		})
		if err != nil {
			return total, err
		}
		if changed {
			s.Files = 1
		}
		total.add(s)
	}
	return total, nil
}

// ClaudeKind classifies a transcript line as "human" (typed by the person),
// "agent" (an assistant message in the main thread) or "" (anything else:
// tool results, subagents, injected reminders, notifications).
func ClaudeKind(l *claudeLine) string {
	if l.IsSidechain {
		return ""
	}
	switch l.Type {
	case "assistant":
		return "agent"
	case "user":
	default:
		return ""
	}
	if l.IsMeta || l.Message == nil {
		return ""
	}
	text, isToolResult := claudeText(l.Message.Content)
	if isToolResult {
		return ""
	}
	if len(l.Origin) > 0 && string(l.Origin) != "null" {
		var o struct {
			Kind string `json:"kind"`
		}
		if json.Unmarshal(l.Origin, &o) == nil && o.Kind == "human" {
			return "human"
		}
		return ""
	}
	if len(l.TurnOrigin) > 0 && string(l.TurnOrigin) != "null" {
		var o string
		if json.Unmarshal(l.TurnOrigin, &o) == nil && o != "human" {
			return ""
		}
	}
	// Transcripts written before the origin field existed.
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	if strings.HasPrefix(text, "<") &&
		!strings.HasPrefix(text, "<command-name>") &&
		!strings.HasPrefix(text, "<pasted_content") {
		return ""
	}
	if strings.HasPrefix(text, "Caveat:") || strings.HasPrefix(text, "[Request interrupted") {
		return ""
	}
	return "human"
}

// claudeText returns the leading text of a message for classification only.
func claudeText(raw json.RawMessage) (string, bool) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, false
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return "", false
	}
	var text string
	for _, b := range blocks {
		if b.Type == "tool_result" {
			return "", true
		}
		if b.Type == "text" && text == "" {
			text = b.Text
		}
	}
	return text, false
}
