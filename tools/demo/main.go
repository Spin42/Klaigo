// Command demo fills a klaigo data directory with eight weeks of a fictional
// developer's agent history and serves the dashboard on it, for screenshots
// and demos that show no real person's data.
//
//	TZ=Europe/Brussels go run ./tools/demo -home /tmp/klaigo-demo
package main

import (
	"flag"
	"fmt"
	"log"
	"math/rand"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/spin42/klaigo/internal/app"
	"github.com/spin42/klaigo/internal/metrics"
	"github.com/spin42/klaigo/internal/setup"
	"github.com/spin42/klaigo/internal/store"
	"github.com/spin42/klaigo/internal/web"
)

type project struct {
	name, harness       string
	dirty, ahead, trees int // -1: not a repository
	work                bool
	from, until         int // active between these many days ago
	weight              int // how often it is picked
}

var projects = []project{
	{"billing-api", "claude", 3, 0, 1, true, 56, 0, 5},
	{"web-dashboard", "codex", 12, 4, 0, true, 56, 0, 4},
	{"infra-terraform", "claude", 0, 0, 0, true, 56, 3, 2},
	{"raytracer-rs", "claude", 28, 6, 2, false, 50, 1, 5},
	{"llm-eval-harness", "codex", 9, 15, 3, false, 11, 0, 6},
	{"recipe-app", "codex", 0, 0, 0, false, 40, 6, 3},
	{"home-assistant-config", "hermes", -1, -1, 0, false, 56, 2, 2},
	{"blog", "claude", 2, 0, 0, false, 56, 20, 2},
	{"cli-pomodoro", "claude", 5, 3, 0, false, 56, 33, 2},
	{"dotfiles", "codex", 1, 0, 0, false, 56, 16, 1},
	{"game-jam-2026", "claude", 14, 2, 0, false, 52, 24, 3},
}

func main() {
	home := flag.String("home", "", "klaigo data directory to create (must not exist)")
	port := flag.Int("port", 7860, "port for the dashboard")
	nowFlag := flag.String("now", "2026-12-10T22:40:00+01:00", "the demo's current time, RFC 3339")
	seed := flag.Int64("seed", 42, "random seed")
	serve := flag.Bool("serve", true, "serve the dashboard after seeding")
	summary := flag.Bool("summary", false, "print the terminal summary setup shows")
	flag.Parse()
	if *home == "" {
		log.Fatal("demo: -home is required")
	}
	if _, err := os.Stat(*home); err == nil {
		log.Fatalf("demo: %s exists; pick a new directory", *home)
	}
	os.Setenv("KLAIGO_HOME", *home)
	os.Setenv("KLAIGO_NOW", *nowFlag)
	now := app.Now()

	s := app.DefaultSettings()
	s.Port = *port
	s.LeadMinutes = 30
	if err := app.SaveSettings(s); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(app.TokenPath(), []byte("demo\n"), 0o600); err != nil {
		log.Fatal(err)
	}
	st, err := store.Open(app.DBPath(), 5*time.Second)
	if err != nil {
		log.Fatal(err)
	}
	defer st.Close()

	g := &gen{st: st, r: rand.New(rand.NewSource(*seed)), now: now}
	if err := st.Tx(func(tx *store.Store) error { g.st = tx; return g.history() }); err != nil {
		log.Fatal(err)
	}
	g.st = st
	if err := g.finish(); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("demo data in %s (%d prompts)\n", *home, g.prompts)
	if *summary {
		d, err := metrics.Build(st, s, now)
		if err != nil {
			log.Fatal(err)
		}
		setup.Summary(os.Stdout, d, s)
	}
	if !*serve {
		return
	}
	u := "http://127.0.0.1:" + strconv.Itoa(*port) + "/k/demo/"
	fmt.Println("dashboard:", u)
	srv := web.New(st, "demo", *port, func(*store.Store, string, time.Time, string) error { return nil })
	log.Fatal(http.ListenAndServe("127.0.0.1:"+strconv.Itoa(*port), srv))
}

type gen struct {
	st      *store.Store
	r       *rand.Rand
	now     time.Time
	prompts int
	n       int
}

func (g *gen) history() error {
	today := time.Date(g.now.Year(), g.now.Month(), g.now.Day(), 0, 0, 0, 0, time.Local)
	for ago := 56; ago >= 0; ago-- {
		day := today.AddDate(0, 0, -ago)
		wd := day.Weekday()
		recent := ago <= 16
		weekend := wd == time.Saturday || wd == time.Sunday
		// Days off: most Sundays and some Saturdays, rarer in the last weeks.
		off := wd == time.Sunday && (!recent || ago == 11 || ago == 4) || wd == time.Saturday && g.r.Float64() < 0.35 && !recent
		if off {
			continue
		}
		if !weekend {
			if err := g.block(day, ago, true, 9*60+30, 12*60+15); err != nil {
				return err
			}
			if err := g.block(day, ago, true, 13*60+45, 17*60+30); err != nil {
				return err
			}
		}
		// Evenings on side projects: more often, and later, in recent weeks.
		p := map[time.Weekday]float64{time.Monday: .35, time.Tuesday: .7, time.Wednesday: .75, time.Thursday: .8, time.Friday: .5, time.Saturday: .6, time.Sunday: .3}[wd]
		if recent {
			p += .2
		}
		if ago == 0 {
			if err := g.block(day, ago, false, 21*60, 22*60+38); err != nil {
				return err
			}
			continue
		}
		if g.r.Float64() > p {
			continue
		}
		end := 23*60 + 5 // minutes after midnight of day; above 24*60 is past midnight
		switch wd {
		case time.Tuesday, time.Wednesday, time.Thursday:
			end = 23*60 + 50
		case time.Friday, time.Saturday:
			end = 24*60 + 40
		}
		if recent {
			end += 35
		}
		if ago > 35 {
			end -= 30
		}
		end += g.r.Intn(70) - 35
		start := 20*60 + 30 + g.r.Intn(60)
		if weekend {
			start = 15*60 + g.r.Intn(120)
		}
		if err := g.block(day, ago, false, start, end); err != nil {
			return err
		}
	}
	return nil
}

// block types prompts between two times of a day, in stretches on one
// project at a time.
func (g *gen) block(day time.Time, ago int, work bool, from, to int) error {
	t := day.Add(time.Duration(from) * time.Minute)
	end := day.Add(time.Duration(to) * time.Minute)
	for t.Before(end) {
		p := g.pick(ago, work)
		if p == nil {
			return nil
		}
		stretch := t.Add(time.Duration(25+g.r.Intn(80)) * time.Minute)
		if stretch.After(end) {
			stretch = end
		}
		g.n++
		sess := fmt.Sprintf("%s-%d", p.name, g.n)
		dir := "/home/dev/code/" + p.name
		if err := g.st.TouchSession(p.harness, sess, dir, t); err != nil {
			return err
		}
		for t.Before(stretch) {
			g.prompts++
			uid := fmt.Sprintf("h%d", g.prompts)
			if err := g.st.Message(p.harness, uid, sess, t, "human"); err != nil {
				return err
			}
			if err := g.st.TouchSession(p.harness, sess, dir, t); err != nil {
				return err
			}
			turn := time.Duration(40+g.r.Intn(360)) * time.Second
			if err := g.st.Message(p.harness, "a"+uid, sess, t.Add(turn), "agent"); err != nil {
				return err
			}
			if err := g.st.Turn(p.harness, "t"+uid, sess, t.Add(turn), turn); err != nil {
				return err
			}
			t = t.Add(turn + time.Duration(1+g.r.Intn(9))*time.Minute)
		}
		t = t.Add(time.Duration(g.r.Intn(12)) * time.Minute)
	}
	return nil
}

func (g *gen) pick(ago int, work bool) *project {
	var pool []*project
	total := 0
	for i := range projects {
		p := &projects[i]
		if p.work != work || ago > p.from || ago < p.until {
			continue
		}
		pool = append(pool, p)
		total += p.weight
	}
	if total == 0 {
		return nil
	}
	n := g.r.Intn(total)
	for _, p := range pool {
		if n < p.weight {
			return p
		}
		n -= p.weight
	}
	return pool[len(pool)-1]
}

// finish sets repository state, decisions, past dumps and last night's items.
func (g *gen) finish() error {
	for _, p := range projects {
		if _, err := g.st.DB.Exec(`UPDATE projects SET repo_dirty = ?, repo_ahead = ?, repo_worktrees = ?, repo_checked_at = ? WHERE label = ?`,
			p.dirty, p.ahead, p.trees, g.now.Unix(), p.name); err != nil {
			return err
		}
	}
	states := map[string][2]string{
		"dotfiles":      {"parked", "Restart when the new laptop arrives"},
		"game-jam-2026": {"killed", "The jam is over; the idea lives on in raytracer-rs"},
		"recipe-app":    {"done", ""},
	}
	for name, sn := range states {
		if _, err := g.st.DB.Exec(`UPDATE projects SET state = ?, note = ?, state_at = ? WHERE label = ?`, sn[0], sn[1], g.now.AddDate(0, 0, -5).Unix(), name); err != nil {
			return err
		}
	}
	today := time.Date(g.now.Year(), g.now.Month(), g.now.Day(), 0, 0, 0, 0, time.Local)
	// Dumps on a few past nights, one skipped.
	for _, ago := range []int{9, 7, 6, 3, 2, 1} {
		ev := today.AddDate(0, 0, -ago)
		at := ev.Add(23*time.Hour + 20*time.Minute)
		skipped := ago == 6
		res, err := g.st.DB.Exec(`INSERT INTO dumps (night, opened_at, closed_at, skipped, body) VALUES (?, ?, ?, ?, '')`,
			ev.Format("2006-01-02"), at.Unix(), at.Add(5*time.Minute).Unix(), skipped)
		if err != nil {
			return err
		}
		if ago != 1 {
			continue
		}
		id, _ := res.LastInsertId()
		var billing int64
		_ = g.st.DB.QueryRow(`SELECT id FROM projects WHERE label = 'billing-api'`).Scan(&billing)
		items := []struct {
			kind, text string
			proj       any
		}{
			{"first_step", "Write the failing test for the invoice rounding bug", billing},
			{"decision", "Fold llm-eval-harness into work, or keep it a side project?", nil},
			{"decision", "Postgres or SQLite for the next prototype?", nil},
		}
		for _, it := range items {
			if _, err := g.st.DB.Exec(`INSERT INTO items (dump_id, kind, text, project_id, created_at) VALUES (?, ?, ?, ?, ?)`,
				id, it.kind, it.text, it.proj, at.Unix()); err != nil {
				return err
			}
		}
	}
	return nil
}
