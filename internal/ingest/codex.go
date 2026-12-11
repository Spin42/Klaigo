package ingest

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/spin42/klaigo/internal/store"
)

// Codex reads Codex CLI rollouts: $CODEX_HOME/sessions/YYYY/MM/DD/rollout-*.jsonl,
// compressed to .jsonl.zst once they are a week old.
type Codex struct{}

func (Codex) Harness() string { return "codex" }

func CodexDir() string {
	if d := os.Getenv("CODEX_HOME"); d != "" {
		return d
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".codex")
}

func (Codex) Available() bool {
	_, err := os.Stat(filepath.Join(CodexDir(), "sessions"))
	return err == nil
}

type codexLine struct {
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
	Payload   struct {
		Type         string          `json:"type"`
		ID           string          `json:"id"`
		Cwd          string          `json:"cwd"`
		ThreadSource json.RawMessage `json:"thread_source"`
		TurnID       string          `json:"turn_id"`
		DurationMs   int64           `json:"duration_ms"`
		Attribution  *struct {
			Trigger string `json:"turn_trigger"`
		} `json:"turn_attribution"`
		Item *struct {
			Type string `json:"type"`
			ID   string `json:"id"`
		} `json:"item"`
	} `json:"payload"`
}

// humanTriggers are turn triggers that mean a person submitted the prompt,
// from the terminal, the queue or the phone app.
var humanTriggers = map[string]bool{"user": true, "queue": true, "remote_ios": true}

// codexState is what one rollout file contributes across incremental reads.
type codexState struct {
	session, dir string
	skip         bool
	triggers     map[string]string // turn id -> trigger
}

func (c Codex) Ingest(st *store.Store) (Stats, error) {
	var total Stats
	root := filepath.Join(CodexDir(), "sessions")
	plain, _ := filepath.Glob(filepath.Join(root, "*", "*", "*", "rollout-*.jsonl"))
	zst, _ := filepath.Glob(filepath.Join(root, "*", "*", "*", "rollout-*.jsonl.zst"))
	have := map[string]bool{}
	for _, f := range plain {
		have[f] = true
	}
	files := plain
	for _, f := range zst {
		if !have[strings.TrimSuffix(f, ".zst")] {
			files = append(files, f)
		}
	}
	for _, f := range files {
		cs := &codexState{triggers: map[string]string{}}
		source := "codex:" + strings.TrimSuffix(f, ".zst")
		// The file's session lives in its first line; recover it when
		// resuming from a cursor.
		if _, aux := st.Cursor(source); aux != "" {
			if meta := firstLine(f); meta != nil {
				_ = codexLineInto(st, cs, meta, &Stats{})
			}
		}
		var s Stats
		var changed bool
		var err error
		fn := func(b []byte) error { return codexLineInto(st, cs, b, &s) }
		if strings.HasSuffix(f, ".zst") {
			changed, err = zstFile(st, source, f, fn)
		} else {
			changed, err = jsonlFile(st, source, f, fn)
		}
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

func codexLineInto(st *store.Store, cs *codexState, b []byte, s *Stats) error {
	var l codexLine
	if json.Unmarshal(b, &l) != nil {
		return nil
	}
	t, ok := parseTime(l.Timestamp)
	if !ok {
		return nil
	}
	p := &l.Payload
	if l.Type == "session_meta" {
		if cs.session != "" {
			return nil // later session_meta lines describe forks of the same file
		}
		cs.session = p.ID
		var src string
		_ = json.Unmarshal(p.ThreadSource, &src)
		cs.skip = src != "" && src != "user"
		cs.dir = store.GitRoot(p.Cwd)
		if cs.skip || cs.session == "" {
			return nil
		}
		return st.TouchSession("codex", cs.session, cs.dir, t)
	}
	if cs.skip || cs.session == "" || l.Type != "event_msg" {
		return nil
	}
	switch p.Type {
	case "task_started":
		if p.Attribution != nil {
			cs.triggers[p.TurnID] = p.Attribution.Trigger
		}
	case "task_complete":
		s.Turns++
		if err := st.TouchSession("codex", cs.session, cs.dir, t); err != nil {
			return err
		}
		return st.Turn("codex", cs.session+":"+p.TurnID, cs.session, t, time.Duration(p.DurationMs)*time.Millisecond)
	case "user_message": // rollouts from older Codex versions
		s.Human++
		if err := st.TouchSession("codex", cs.session, cs.dir, t); err != nil {
			return err
		}
		return st.Message("codex", cs.session+":"+l.Timestamp, cs.session, t, "human")
	case "item_completed":
		if p.Item == nil {
			return nil
		}
		var kind string
		switch p.Item.Type {
		case "UserMessage":
			trig, known := cs.triggers[p.TurnID]
			if known && !humanTriggers[trig] {
				return nil
			}
			kind = "human"
			s.Human++
		case "AgentMessage":
			kind = "agent"
			s.Agent++
		default:
			return nil
		}
		if err := st.TouchSession("codex", cs.session, cs.dir, t); err != nil {
			return err
		}
		return st.Message("codex", cs.session+":"+p.Item.ID, cs.session, t, kind)
	}
	return nil
}

// zstFile reads a compressed rollout once; it does not change after compression.
func zstFile(st *store.Store, source, path string, fn func([]byte) error) (bool, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	ident := "zst:" + strconv.FormatInt(fi.ModTime().UnixNano(), 10) + ":" + strconv.FormatInt(fi.Size(), 10)
	if _, aux := st.Cursor(source); aux == ident || strings.HasPrefix(aux, "zst:") {
		return false, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	dec, err := zstd.NewReader(f)
	if err != nil {
		return false, err
	}
	defer dec.Close()
	sc := bufio.NewScanner(dec)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	err = st.Tx(func(st *store.Store) error {
		for sc.Scan() {
			if line := bytes.TrimSpace(sc.Bytes()); len(line) > 0 {
				if err := fn(line); err != nil {
					return err
				}
			}
		}
		if err := sc.Err(); err != nil {
			return err
		}
		return st.SetCursor(source, fi.Size(), ident)
	})
	return true, err
}

func firstLine(path string) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var r *bufio.Reader
	if strings.HasSuffix(path, ".zst") {
		dec, err := zstd.NewReader(f)
		if err != nil {
			return nil
		}
		defer dec.Close()
		r = bufio.NewReaderSize(dec, 1<<20)
	} else {
		r = bufio.NewReaderSize(f, 1<<20)
	}
	line, _ := r.ReadBytes('\n')
	return line
}
