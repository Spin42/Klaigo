// Package report computes the descriptive views: last activity per night,
// human prompts after the declared bedtime, and the project list.
package report

import (
	"database/sql"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/klaigo/klaigo/internal/app"
	"github.com/klaigo/klaigo/internal/night"
	"github.com/klaigo/klaigo/internal/store"
)

type NightStat struct {
	Night       night.Night
	Last        time.Time // last message of the night, zero if none
	LastHuman   time.Time
	Human       int // human prompts during the night (18:00 to night end)
	Late        int // human prompts after bedtime
	Dumped      bool
	Skipped     bool
	Harnesses   string
}

// Nights returns stats for the `days` nights ending with the night of now,
// oldest first.
func Nights(st *store.Store, s app.Settings, now time.Time, days int) []NightStat {
	lead := app.EffectiveLead(s)
	cur := night.Of(now, s, lead)
	var out []NightStat
	for i := days - 1; i >= 0; i-- {
		n := night.ForEvening(cur.Evening.AddDate(0, 0, -i), s, lead)
		ns := NightStat{Night: n}
		from := n.Evening.Add(12 * time.Hour).Unix()
		to := n.End.Unix()
		var last, lastHuman sql.NullInt64
		_ = st.DB.QueryRow(`SELECT MAX(ts) FROM messages WHERE ts >= ? AND ts < ?`, from, to).Scan(&last)
		_ = st.DB.QueryRow(`SELECT MAX(ts), COUNT(*) FROM messages WHERE kind = 'human' AND ts >= ? AND ts < ?`,
			n.Evening.Add(18*time.Hour).Unix(), to).Scan(&lastHuman, &ns.Human)
		_ = st.DB.QueryRow(`SELECT COUNT(*) FROM messages WHERE kind = 'human' AND ts >= ? AND ts < ?`,
			n.Bedtime.Unix(), to).Scan(&ns.Late)
		_ = st.DB.QueryRow(`SELECT COALESCE(GROUP_CONCAT(DISTINCT harness), '') FROM messages WHERE ts >= ? AND ts < ?`,
			from, to).Scan(&ns.Harnesses)
		if last.Valid {
			ns.Last = time.Unix(last.Int64, 0)
		}
		if lastHuman.Valid {
			ns.LastHuman = time.Unix(lastHuman.Int64, 0)
		}
		var closed, skipped sql.NullInt64
		_ = st.DB.QueryRow(`SELECT MAX(closed_at IS NOT NULL), MAX(skipped) FROM dumps WHERE night = ?`, n.Key).Scan(&closed, &skipped)
		ns.Dumped = closed.Valid && closed.Int64 == 1
		ns.Skipped = skipped.Valid && skipped.Int64 == 1
		out = append(out, ns)
	}
	return out
}

type Week struct {
	Start  time.Time
	Late   int
	Nights int // nights with any human prompt after 18:00
}

// Weeks groups nights by the Monday-starting week of their evening.
func Weeks(ns []NightStat) []Week {
	var out []Week
	for _, n := range ns {
		e := n.Night.Evening
		off := (int(e.Weekday()) + 6) % 7
		start := e.AddDate(0, 0, -off)
		if len(out) == 0 || !out[len(out)-1].Start.Equal(start) {
			out = append(out, Week{Start: start})
		}
		w := &out[len(out)-1]
		w.Late += n.Late
		if n.Human > 0 {
			w.Nights++
		}
	}
	return out
}

// Bucket places a time on the evening axis, 18:00 to 06:00, in half hours.
// Times outside the axis clamp to its ends.
func Bucket(n night.Night, t time.Time) int {
	start := n.Evening.Add(18 * time.Hour)
	b := int(t.Sub(start) / (30 * time.Minute))
	if b < 0 {
		return 0
	}
	if b > 23 {
		return 23
	}
	return b
}

// Text writes the spike report: projects of the last 14 days and the last
// message time of each night as a text histogram.
func Text(w io.Writer, st *store.Store, s app.Settings, now time.Time, days int) {
	since := now.AddDate(0, 0, -14)
	ps, _ := st.Projects(since)
	fmt.Fprintf(w, "Projects with sessions in the last 14 days: %d (active limit %d)\n", len(ps), s.ActiveLimit)
	for _, p := range ps {
		fmt.Fprintf(w, "  %-28s %-7s %3d sessions  last %s  %s\n", trunc(p.Label, 28), p.State, p.Sessions,
			p.LastAt.Format("Mon 02 Jan 15:04"), p.Harnesses)
	}
	fmt.Fprintln(w)
	lead := app.EffectiveLead(s)
	fmt.Fprintf(w, "Last message per night, 18:00 to 06:00 (| = bedtime, lead time %d min)\n", lead)
	ns := Nights(st, s, now, days)
	for _, n := range ns {
		bar := []byte(strings.Repeat(" ", 24))
		if bb := Bucket(n.Night, n.Night.Bedtime); bb >= 0 && bb < 24 {
			bar[bb] = '|'
		}
		last := "      "
		if !n.Last.IsZero() {
			b := Bucket(n.Night, n.Last)
			for i := 0; i <= b; i++ {
				if bar[i] != '|' {
					bar[i] = '#'
				}
			}
			last = n.Last.Format("15:04")
		}
		mark := ""
		if n.Late > 0 {
			mark = fmt.Sprintf("  %d after bedtime", n.Late)
		}
		fmt.Fprintf(w, "  %s  %s  %-5s%s\n", n.Night.Evening.Format("Mon 02 Jan"), string(bar), last, mark)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Human prompts after bedtime, per week:")
	for _, wk := range Weeks(ns) {
		fmt.Fprintf(w, "  week of %s  %3d  (nights with evening prompts: %d)\n", wk.Start.Format("02 Jan"), wk.Late, wk.Nights)
	}
}

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
