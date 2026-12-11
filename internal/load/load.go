// Package load estimates how many projects a person is carrying.
//
// Each project contributes a weight between 0 and 1, from metadata only:
//
//	weight = recency × engagement × openness × decision
//
//	recency     0.5^(days since the person last typed a prompt there / half-life)
//	engagement  0.5 + 0.05 per distinct day worked in the last 30, at most 1:
//	            a one-off visit counts less than a pet project
//	openness    1 when the repository has uncommitted changes or commits on
//	            no remote, or is not a repository; 0.6 when clean and pushed
//	decision    active 1, parked 0.25, killed or done 0
//
// The sum is shown as a number of projects, next to the declared limit.
package load

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/klaigo/klaigo/internal/app"
	"github.com/klaigo/klaigo/internal/store"
)

// Window is how far back a project can still contribute.
const Window = 90 * 24 * time.Hour

const (
	settledFactor = 0.6
	parkedFactor  = 0.25
	minShown      = 0.05
)

type Entry struct {
	ID          int64
	Label       string
	State       string
	Note        string
	Dirs        []string
	Harnesses   string
	LastHuman   time.Time // last prompt the person typed; last session activity if none
	Days        float64   // since LastHuman
	ActiveDays  int       // distinct days with typed prompts, last 30 days
	Dirty       int       // -1 unknown
	Ahead       int       // -1 unknown
	Recency     float64
	Engagement  float64
	Openness    float64
	Decision    float64
	Weight      float64
	Reasons     []string
}

// Compute returns every project with a non-negligible weight or activity
// in the last 14 days, heaviest first, and the total weight.
func Compute(st *store.Store, halfLifeDays int, now time.Time) ([]Entry, float64, error) {
	if halfLifeDays <= 0 {
		halfLifeDays = 7
	}
	rows, err := st.DB.Query(`
SELECT p.id, p.label, p.state, p.note, p.repo_dirty, p.repo_ahead,
       COALESCE((SELECT MAX(m.ts) FROM messages m JOIN sessions se
                 ON se.harness = m.harness AND se.session_id = m.session_id
                 WHERE se.project_id = p.id AND m.kind = 'human'), 0),
       COALESCE((SELECT MAX(se.last_at) FROM sessions se WHERE se.project_id = p.id), 0),
       COALESCE((SELECT COUNT(DISTINCT date(m.ts, 'unixepoch', 'localtime')) FROM messages m JOIN sessions se
                 ON se.harness = m.harness AND se.session_id = m.session_id
                 WHERE se.project_id = p.id AND m.kind = 'human' AND m.ts >= ?), 0),
       COALESCE((SELECT GROUP_CONCAT(DISTINCT se.harness) FROM sessions se WHERE se.project_id = p.id), '')
FROM projects p WHERE p.merged_into IS NULL`, now.AddDate(0, 0, -30).Unix())
	if err != nil {
		return nil, 0, err
	}
	var out []Entry
	for rows.Next() {
		var e Entry
		var human, last int64
		if err := rows.Scan(&e.ID, &e.Label, &e.State, &e.Note, &e.Dirty, &e.Ahead, &human, &last, &e.ActiveDays, &e.Harnesses); err != nil {
			rows.Close()
			return nil, 0, err
		}
		ts := human
		if ts == 0 {
			ts = last
		}
		if ts == 0 || now.Sub(time.Unix(ts, 0)) > Window {
			continue
		}
		e.LastHuman = time.Unix(ts, 0)
		weigh(&e, halfLifeDays, now)
		recent := now.Sub(e.LastHuman) <= 14*24*time.Hour
		if e.Weight >= minShown || recent {
			out = append(out, e)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	var total float64
	for i := range out {
		total += out[i].Weight
		out[i].Dirs = dirs(st, out[i].ID)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Weight != out[j].Weight {
			return out[i].Weight > out[j].Weight
		}
		return out[i].LastHuman.After(out[j].LastHuman)
	})
	return out, total, nil
}

func weigh(e *Entry, halfLife int, now time.Time) {
	e.Days = now.Sub(e.LastHuman).Hours() / 24
	if e.Days < 0 {
		e.Days = 0
	}
	e.Recency = math.Pow(0.5, e.Days/float64(halfLife))
	e.Engagement = math.Min(1, 0.5+0.05*float64(e.ActiveDays))
	switch {
	case e.Dirty > 0 || e.Ahead > 0:
		e.Openness = 1
		var parts []string
		if e.Dirty > 0 {
			parts = append(parts, strconv.Itoa(e.Dirty)+" uncommitted files")
		}
		if e.Ahead > 0 {
			parts = append(parts, strconv.Itoa(e.Ahead)+" commits on no remote")
		}
		e.Reasons = append(e.Reasons, strings.Join(parts, ", "))
	case e.Dirty == 0 && e.Ahead == 0:
		e.Openness = settledFactor
		e.Reasons = append(e.Reasons, "repository clean and pushed")
	default:
		e.Openness = 1
	}
	switch e.State {
	case "parked":
		e.Decision = parkedFactor
	case "killed", "done":
		e.Decision = 0
	default:
		e.Decision = 1
	}
	e.Weight = e.Recency * e.Engagement * e.Openness * e.Decision
}

func dirs(st *store.Store, id int64) []string {
	var out []string
	rows, err := st.DB.Query(`SELECT dir FROM project_dirs WHERE project_id = ? ORDER BY dir`, id)
	if err != nil {
		return nil
	}
	defer rows.Close()
	for rows.Next() {
		var d string
		if rows.Scan(&d) == nil {
			out = append(out, d)
		}
	}
	return out
}

// ScanRepos refreshes the repository state of projects active within the
// window. Only counts are stored, never file names or commit messages.
func ScanRepos(st *store.Store, now time.Time) int {
	rows, err := st.DB.Query(`
SELECT p.id FROM projects p WHERE p.merged_into IS NULL AND p.state NOT IN ('killed', 'done')
  AND EXISTS (SELECT 1 FROM sessions se WHERE se.project_id = p.id AND se.last_at >= ?)`, now.Add(-Window).Unix())
	if err != nil {
		return 0
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		dirty, ahead := -1, -1
		for _, d := range dirs(st, id) {
			dd, aa, ok := RepoState(d)
			if !ok {
				continue
			}
			dirty, ahead = max(dirty, 0)+dd, max(ahead, 0)+aa
		}
		_, _ = st.DB.Exec(`UPDATE projects SET repo_dirty = ?, repo_ahead = ?, repo_checked_at = ? WHERE id = ?`,
			dirty, ahead, now.Unix(), id)
	}
	return len(ids)
}

// RepoState counts uncommitted files and commits that are on no remote.
func RepoState(dir string) (dirty, ahead int, ok bool) {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return 0, 0, false
	}
	out, err := git(dir, "status", "--porcelain=v1", "--untracked-files=normal")
	if err != nil {
		return 0, 0, false
	}
	for _, l := range strings.Split(out, "\n") {
		if strings.TrimSpace(l) != "" {
			dirty++
		}
	}
	if c, err := git(dir, "rev-list", "--count", "HEAD", "--not", "--remotes"); err == nil {
		ahead, _ = strconv.Atoi(strings.TrimSpace(c))
	}
	return dirty, ahead, true
}

func git(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
	b, err := cmd.Output()
	return string(b), err
}


// Text writes the load as a plain list.
func Text(w io.Writer, entries []Entry, total float64, s app.Settings) {
	fmt.Fprintf(w, "You are carrying about %.1f projects' worth. Your declared limit: %d active projects.\n", total, s.ActiveLimit)
	fmt.Fprintf(w, "Each project counts by how recently you typed in it (halves every %d idle days), how many days you\n", halfLife(s))
	fmt.Fprintln(w, "worked on it this month, whether its repository has unfinished work, and your decision on it.")
	fmt.Fprintln(w)
	for _, e := range entries {
		state := e.State
		if e.Note != "" {
			state += ": " + e.Note
		}
		why := strings.Join(e.Reasons, "; ")
		fmt.Fprintf(w, "  %4.2f  %-24s last typed %-10s %2d days this month  %-8s %s\n",
			e.Weight, trunc(e.Label, 24), agoDays(e.Days), e.ActiveDays, trunc(state, 8), why)
	}
	var old int
	for _, e := range entries {
		if e.State == "active" && e.Days > 14 {
			old++
		}
	}
	if old > 0 {
		fmt.Fprintf(w, "\n%d active projects have not been touched for more than 14 days and have no park or kill decision.\n", old)
	}
}

func halfLife(s app.Settings) int {
	if s.LoadHalfLife <= 0 {
		return 7
	}
	return s.LoadHalfLife
}

func agoDays(d float64) string {
	switch {
	case d < 1:
		return "today"
	case d < 2:
		return "yesterday"
	}
	return strconv.Itoa(int(d)) + " days ago"
}

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
