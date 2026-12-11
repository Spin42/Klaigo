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

	"github.com/spin42/klaigo/internal/app"
	"github.com/spin42/klaigo/internal/store"
)

// Window is how far back a project can still contribute.
const Window = 90 * 24 * time.Hour

const (
	settledFactor = 0.6
	parkedFactor  = 0.25
	minShown      = 0.05
)

type Entry struct {
	ID         int64
	Label      string
	State      string
	Note       string
	Dirs       []string
	Harnesses  string
	LastHuman  time.Time // last prompt the person typed; last session activity if none
	Days       float64   // since LastHuman
	ActiveDays int       // distinct days with typed prompts, last 30 days
	Dirty      int       // -1 unknown
	Ahead      int       // -1 unknown
	Worktrees  int       // linked worktrees besides the main checkout
	Recency    float64
	Engagement float64
	Openness   float64
	Decision   float64
	Weight     float64
	Reasons    []string
}

// Prompt is one prompt the person typed, attributed to a project.
type Prompt struct {
	At      time.Time
	Project int64
}

type project struct {
	ID          int64
	Label       string
	State       string
	Note        string
	StateAt     time.Time
	Dirty       int
	Ahead       int
	Worktrees   int
	Harnesses   string
	LastSession time.Time
	prompts     []time.Time // ascending
}

// Snapshot holds the projects and typed prompts of the last 120 days so the
// load can be weighed at any moment in that range without new queries.
type Snapshot struct {
	Prompts  []Prompt // ascending
	projects []*project
	st       *store.Store
}

// Load reads a snapshot from the store.
func Load(st *store.Store, now time.Time) (*Snapshot, error) {
	since := now.AddDate(0, 0, -120)
	sn := &Snapshot{st: st}
	byID := map[int64]*project{}
	rows, err := st.DB.Query(`
SELECT p.id, p.label, p.state, p.note, p.state_at, p.repo_dirty, p.repo_ahead, p.repo_worktrees,
       COALESCE((SELECT GROUP_CONCAT(DISTINCT se.harness) FROM sessions se WHERE se.project_id = p.id), ''),
       COALESCE((SELECT MAX(se.last_at) FROM sessions se WHERE se.project_id = p.id), 0)
FROM projects p WHERE p.merged_into IS NULL`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		p := &project{}
		var stateAt, last int64
		if err := rows.Scan(&p.ID, &p.Label, &p.State, &p.Note, &stateAt, &p.Dirty, &p.Ahead, &p.Worktrees, &p.Harnesses, &last); err != nil {
			rows.Close()
			return nil, err
		}
		p.StateAt, p.LastSession = time.Unix(stateAt, 0), time.Unix(last, 0)
		sn.projects = append(sn.projects, p)
		byID[p.ID] = p
	}
	rows.Close()
	rows, err = st.DB.Query(`
SELECT m.ts, COALESCE(se.project_id, 0) FROM messages m
JOIN sessions se ON se.harness = m.harness AND se.session_id = m.session_id
WHERE m.kind = 'human' AND m.ts >= ? ORDER BY m.ts`, since.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var ts, pid int64
		if err := rows.Scan(&ts, &pid); err != nil {
			return nil, err
		}
		t := time.Unix(ts, 0)
		sn.Prompts = append(sn.Prompts, Prompt{At: t, Project: pid})
		if p := byID[pid]; p != nil {
			p.prompts = append(p.prompts, t)
		}
	}
	return sn, rows.Err()
}

// At weighs every project as of t, heaviest first. A ledger decision made
// after t does not apply before it.
func (sn *Snapshot) At(t time.Time, halfLifeDays int) ([]Entry, float64) {
	if halfLifeDays <= 0 {
		halfLifeDays = 7
	}
	monthAgo := t.AddDate(0, 0, -30)
	var out []Entry
	for _, p := range sn.projects {
		i := sort.Search(len(p.prompts), func(i int) bool { return p.prompts[i].After(t) })
		var last time.Time
		if i > 0 {
			last = p.prompts[i-1]
		} else if !p.LastSession.After(t) && !p.LastSession.IsZero() && p.LastSession.Unix() > 0 {
			last = p.LastSession // sessions seen only through hooks
		}
		if last.IsZero() || t.Sub(last) > Window {
			continue
		}
		days := map[string]bool{}
		for j := i - 1; j >= 0 && p.prompts[j].After(monthAgo); j-- {
			days[p.prompts[j].Format("2006-01-02")] = true
		}
		e := Entry{ID: p.ID, Label: p.Label, State: p.State, Note: p.Note, Harnesses: p.Harnesses,
			LastHuman: last, ActiveDays: len(days), Dirty: p.Dirty, Ahead: p.Ahead, Worktrees: p.Worktrees}
		if p.StateAt.After(t) {
			e.State, e.Note = "active", ""
		}
		weigh(&e, halfLifeDays, t)
		// Decided projects stay listed so the decision can be reversed.
		if e.Weight >= minShown || t.Sub(last) <= 14*24*time.Hour || e.State != "active" {
			out = append(out, e)
		}
	}
	var total float64
	for _, e := range out {
		total += e.Weight
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Weight != out[j].Weight {
			return out[i].Weight > out[j].Weight
		}
		return out[i].LastHuman.After(out[j].LastHuman)
	})
	return out, total
}

// Compute returns every project with a non-negligible weight or activity
// in the last 14 days, heaviest first, with their directories, and the total.
func Compute(st *store.Store, halfLifeDays int, now time.Time) ([]Entry, float64, error) {
	sn, err := Load(st, now)
	if err != nil {
		return nil, 0, err
	}
	out, total := sn.At(now, halfLifeDays)
	for i := range out {
		out[i].Dirs = dirs(st, out[i].ID)
	}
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
	case e.Dirty > 0 || e.Ahead > 0 || e.Worktrees > 0:
		e.Openness = 1
		var parts []string
		if e.Dirty > 0 {
			parts = append(parts, strconv.Itoa(e.Dirty)+" uncommitted files")
		}
		if e.Ahead > 0 {
			parts = append(parts, strconv.Itoa(e.Ahead)+" commits on no remote")
		}
		if e.Worktrees > 0 {
			parts = append(parts, strconv.Itoa(e.Worktrees)+" extra worktrees")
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
		dirty, ahead, trees := -1, -1, 0
		for _, d := range dirs(st, id) {
			r, ok := RepoState(d)
			if !ok {
				continue
			}
			dirty, ahead, trees = max(dirty, 0)+r.Dirty, max(ahead, 0)+r.Ahead, trees+r.Worktrees
		}
		_, _ = st.DB.Exec(`UPDATE projects SET repo_dirty = ?, repo_ahead = ?, repo_worktrees = ?, repo_checked_at = ? WHERE id = ?`,
			dirty, ahead, trees, now.Unix(), id)
	}
	return len(ids)
}

type Repo struct {
	Dirty     int // uncommitted files, untracked included
	Ahead     int // commits on no remote
	Worktrees int // linked worktrees besides the main checkout
}

// RepoState counts unfinished work in a repository. Counts only: no file
// names or commit messages are kept.
func RepoState(dir string) (Repo, bool) {
	var r Repo
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return r, false
	}
	out, err := git(dir, "status", "--porcelain=v1", "--untracked-files=normal")
	if err != nil {
		return r, false
	}
	r.Dirty = countLines(out, "")
	if c, err := git(dir, "rev-list", "--count", "HEAD", "--not", "--remotes"); err == nil {
		r.Ahead, _ = strconv.Atoi(strings.TrimSpace(c))
	}
	if w, err := git(dir, "worktree", "list", "--porcelain"); err == nil {
		r.Worktrees = max(countLines(w, "worktree ")-1, 0)
	}
	return r, true
}

func countLines(out, prefix string) int {
	n := 0
	for _, l := range strings.Split(out, "\n") {
		if strings.TrimSpace(l) != "" && strings.HasPrefix(l, prefix) {
			n++
		}
	}
	return n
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
		if old == 1 {
			fmt.Fprintln(w, "\n1 active project has not been touched for more than 14 days and has no park or kill decision.")
		} else {
			fmt.Fprintf(w, "\n%d active projects have not been touched for more than 14 days and have no park or kill decision.\n", old)
		}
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

// WIP is a rough size of the unfinished work in a project's repository:
// uncommitted files plus unpushed commits, with each extra worktree
// counted as three. -1 when there is no repository or it was not checked.
func (e Entry) WIP() int {
	if e.Dirty < 0 {
		return -1
	}
	return e.Dirty + max(e.Ahead, 0) + 3*e.Worktrees
}

// Board columns of the project ledger, in display order.
var Columns = []struct{ Key, Title, Hint string }{
	{"lots", "Lots of WIP", "More than 15 uncommitted files and unpushed commits, or several worktrees"},
	{"some", "Some WIP", "A few uncommitted files, unpushed commits or one extra worktree"},
	{"clean", "Clean and pushed", "Nothing unfinished in the repository"},
	{"norepo", "No repository", "Not a git repository, or not checked yet"},
	{"decided", "Decided", "Parked, killed or finished"},
}

// Column places the entry on the ledger board.
func (e Entry) Column() string {
	switch {
	case e.State != "active":
		return "decided"
	case e.WIP() < 0:
		return "norepo"
	case e.WIP() == 0:
		return "clean"
	case e.WIP() > 15 || e.Worktrees >= 2:
		return "lots"
	}
	return "some"
}
