package ingest

import (
	"database/sql"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spin42/klaigo/internal/store"
)

// Hermes reads Hermes Agent's session database, $HERMES_HOME/state.db,
// read-only.
type Hermes struct{}

func (Hermes) Harness() string { return "hermes" }

func HermesDir() string {
	if d := os.Getenv("HERMES_HOME"); d != "" {
		return d
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".hermes")
}

func (Hermes) Available() bool {
	_, err := os.Stat(filepath.Join(HermesDir(), "state.db"))
	return err == nil
}

// hermesSyntheticPrefixes mark user-role rows that Hermes writes itself:
// continuation nudges, compression summaries and notifications.
var hermesSyntheticPrefixes = []string{
	"[System:",
	"[IMPORTANT: Background process ",
	"[Your active task list was preserved across context compression]",
	"Continue from the compressed conversation context above.",
	"You've reached the maximum number of tool-calling iterations allowed.",
	"You just executed tool calls but returned an empty response.",
	"Your previous turn indicated a tool call but none was included.",
}

// hermesSkipSources are sessions no person typed into.
var hermesSkipSources = map[string]bool{"subagent": true, "cron": true, "kanban": true}

func (h Hermes) Ingest(st *store.Store) (Stats, error) {
	var s Stats
	path := filepath.Join(HermesDir(), "state.db")
	src, err := sql.Open("sqlite", fmt.Sprintf("file:%s?mode=ro&_pragma=busy_timeout(1000)", path))
	if err != nil {
		return s, err
	}
	defer src.Close()

	const source = "hermes:state.db"
	last, _ := st.Cursor(source)
	rows, err := src.Query(`
SELECT m.id, m.session_id, m.role, m.timestamp,
       COALESCE(m.display_kind, ''), COALESCE(m.finish_reason, ''), m.tool_calls IS NULL,
       COALESCE(m.message_uid, ''), COALESCE(m._compressed_summary, 0),
       COALESCE(m.active, 1), COALESCE(m.compacted, 0),
       CASE WHEN m.role = 'user' THEN substr(COALESCE(m.content, ''), 1, 120) ELSE '' END,
       COALESCE(s.cwd, ''), COALESCE(s.git_repo_root, ''), COALESCE(s.source, '')
FROM messages m JOIN sessions s ON s.id = m.session_id
WHERE m.id > ? AND m.role IN ('user', 'assistant')
ORDER BY m.id LIMIT 20000`, last)
	if err != nil {
		return s, err
	}
	type row struct {
		id                         int64
		session, role              string
		ts                         float64
		display, finish            string
		noTools                    bool
		uid                        string
		summary, active, compacted int
		head, cwd, gitRoot, source string
	}
	var batch []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.session, &r.role, &r.ts, &r.display, &r.finish, &r.noTools,
			&r.uid, &r.summary, &r.active, &r.compacted, &r.head, &r.cwd, &r.gitRoot, &r.source); err != nil {
			rows.Close()
			return s, err
		}
		batch = append(batch, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return s, err
	}
	if len(batch) == 0 {
		return s, nil
	}
	s.Files = 1
	err = st.Tx(func(st *store.Store) error {
		for _, r := range batch {
			last = r.id
			if hermesSkipSources[r.source] {
				continue
			}
			sec, frac := math.Modf(r.ts)
			t := time.Unix(int64(sec), int64(frac*1e9))
			var kind string
			switch r.role {
			case "user":
				if r.summary != 0 || (r.active == 0 && r.compacted == 0) ||
					(r.display != "" && r.display != "steer") || hermesSynthetic(r.head) {
					continue
				}
				kind = "human"
			case "assistant":
				if r.finish != "stop" || !r.noTools || r.display != "" {
					continue
				}
				kind = "agent"
			}
			dir := r.gitRoot
			if dir == "" {
				dir = store.GitRoot(r.cwd)
			}
			if err := st.TouchSession("hermes", r.session, dir, t); err != nil {
				return err
			}
			uid := r.uid
			if uid == "" {
				uid = "id:" + strconv.FormatInt(r.id, 10)
			}
			if kind == "human" {
				s.Human++
			} else {
				s.Agent++
			}
			if err := st.Message("hermes", uid, r.session, t, kind); err != nil {
				return err
			}
		}
		return st.SetCursor(source, last, "")
	})
	return s, err
}

func hermesSynthetic(head string) bool {
	head = strings.TrimSpace(head)
	for _, p := range hermesSyntheticPrefixes {
		if strings.HasPrefix(head, p) {
			return true
		}
	}
	return false
}
