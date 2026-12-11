package store

import "time"

// LoopTTL is how long an unresolved first step or decision stays on the
// morning view; afterwards it drops off silently and remains in history.
const LoopTTL = 7 * 24 * time.Hour

// NightClosed reports whether the night's dump was finished or skipped.
func (s *Store) NightClosed(night string) bool {
	var one int
	return s.DB.QueryRow(`SELECT 1 FROM dumps WHERE night = ? AND (closed_at IS NOT NULL OR skipped = 1) LIMIT 1`,
		night).Scan(&one) == nil
}

type Item struct {
	ID        int64
	Kind      string
	Text      string
	ProjectID int64
	Project   string
	CreatedAt time.Time
}

// OpenItems returns the most recent open first step and up to three open
// decisions created within LoopTTL of now.
func (s *Store) OpenItems(now time.Time) (*Item, []Item, error) {
	rows, err := s.DB.Query(`
SELECT i.id, i.kind, i.text, COALESCE(i.project_id, 0), COALESCE(p.label, ''), i.created_at
FROM items i LEFT JOIN projects p ON p.id = i.project_id
WHERE i.resolved_at IS NULL AND i.created_at >= ?
ORDER BY i.created_at DESC, i.id ASC`, now.Add(-LoopTTL).Unix())
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var first *Item
	var decisions []Item
	for rows.Next() {
		var it Item
		var created int64
		if err := rows.Scan(&it.ID, &it.Kind, &it.Text, &it.ProjectID, &it.Project, &created); err != nil {
			return nil, nil, err
		}
		it.CreatedAt = time.Unix(created, 0)
		switch {
		case it.Kind == "first_step" && first == nil:
			c := it
			first = &c
		case it.Kind == "decision" && len(decisions) < 3:
			decisions = append(decisions, it)
		}
	}
	return first, decisions, rows.Err()
}

type Project struct {
	ID          int64
	Label       string
	State       string
	Note        string
	StateAt     time.Time
	Dirs        []string
	Sessions    int
	Harnesses   string
	LastAt      time.Time
	HumanPrompt int
	OpenLoops   int
}

// Projects lists unmerged projects active since `since`, plus every project
// currently marked active, most recently used first.
func (s *Store) Projects(since time.Time) ([]Project, error) {
	rows, err := s.DB.Query(`
SELECT p.id, p.label, p.state, p.note, p.state_at,
       COUNT(DISTINCT se.harness || ':' || se.session_id),
       COALESCE(GROUP_CONCAT(DISTINCT se.harness), ''),
       COALESCE(MAX(se.last_at), p.created_at)
FROM projects p
LEFT JOIN sessions se ON se.project_id = p.id
WHERE p.merged_into IS NULL
GROUP BY p.id
HAVING MAX(se.last_at) >= ?
ORDER BY 8 DESC`, since.Unix())
	if err != nil {
		return nil, err
	}
	var out []Project
	for rows.Next() {
		var p Project
		var stateAt, last int64
		if err := rows.Scan(&p.ID, &p.Label, &p.State, &p.Note, &stateAt, &p.Sessions, &p.Harnesses, &last); err != nil {
			rows.Close()
			return nil, err
		}
		p.StateAt, p.LastAt = time.Unix(stateAt, 0), time.Unix(last, 0)
		out = append(out, p)
	}
	rows.Close()
	for i := range out {
		p := &out[i]
		dr, err := s.DB.Query(`SELECT dir FROM project_dirs WHERE project_id = ? ORDER BY dir`, p.ID)
		if err == nil {
			for dr.Next() {
				var d string
				if dr.Scan(&d) == nil {
					p.Dirs = append(p.Dirs, d)
				}
			}
			dr.Close()
		}
		_ = s.DB.QueryRow(`SELECT COUNT(*) FROM items WHERE project_id = ? AND resolved_at IS NULL`, p.ID).Scan(&p.OpenLoops)
	}
	return out, nil
}

// ActiveCount is the number of unmerged projects in the active state that
// saw a session within the window.
func (s *Store) ActiveCount(since time.Time) int {
	var n int
	_ = s.DB.QueryRow(`
SELECT COUNT(*) FROM projects p
WHERE p.merged_into IS NULL AND p.state = 'active'
  AND EXISTS (SELECT 1 FROM sessions se WHERE se.project_id = p.id AND se.last_at >= ?)`, since.Unix()).Scan(&n)
	return n
}

// SetProjectState records a park, kill or reactivation decision.
func (s *Store) SetProjectState(id int64, state, note string, at time.Time) error {
	_, err := s.DB.Exec(`UPDATE projects SET state = ?, note = ?, state_at = ? WHERE id = ?`, state, note, at.Unix(), id)
	if err == nil {
		err = s.Event(at, "project_"+state, "", "", map[string]any{"project": id, "note": note})
	}
	return err
}

// MergeProject folds project `from` into `into`: its directories, sessions
// and loops move over and `from` disappears from the ledger.
func (s *Store) MergeProject(from, into int64, at time.Time) error {
	if from == into {
		return nil
	}
	return s.Tx(func(s *Store) error {
		for _, q := range []string{
			`UPDATE project_dirs SET project_id = ? WHERE project_id = ?`,
			`UPDATE sessions SET project_id = ? WHERE project_id = ?`,
			`UPDATE items SET project_id = ? WHERE project_id = ?`,
		} {
			if _, err := s.DB.Exec(q, into, from); err != nil {
				return err
			}
		}
		if _, err := s.DB.Exec(`UPDATE projects SET merged_into = ? WHERE id = ?`, into, from); err != nil {
			return err
		}
		return s.Event(at, "project_merged", "", "", map[string]any{"from": from, "into": into})
	})
}

// LeadMinutes derives the wind-down lead time from recent turn durations:
// the 90th percentile over the last 14 days, between 10 and 45 minutes.
func (s *Store) LeadMinutes(now time.Time) int {
	rows, err := s.DB.Query(`SELECT duration_ms FROM turns WHERE ts >= ? ORDER BY duration_ms`, now.Add(-14*24*time.Hour).Unix())
	if err != nil {
		return 30
	}
	defer rows.Close()
	var d []int64
	for rows.Next() {
		var v int64
		if rows.Scan(&v) == nil {
			d = append(d, v)
		}
	}
	if len(d) < 20 {
		return 30
	}
	m := int(d[len(d)*9/10] / 60000)
	switch {
	case m < 10:
		return 10
	case m > 45:
		return 45
	}
	return m
}

// NullID stores 0 as NULL.
func NullID(v int64) any {
	if v == 0 {
		return nil
	}
	return v
}
