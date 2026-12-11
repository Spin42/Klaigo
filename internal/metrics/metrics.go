// Package metrics turns session metadata into the dashboard's indicators.
//
// Every indicator is a proxy built from timestamps of prompts the person
// typed; none measures sleep, stress or attention directly. Each one names
// the research it borrows its rationale from (see refs.go), and its
// thresholds are starting points the person can read and question.
package metrics

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"

	"github.com/spin42/klaigo/internal/app"
	"github.com/spin42/klaigo/internal/load"
	"github.com/spin42/klaigo/internal/night"
	"github.com/spin42/klaigo/internal/store"
)

type Level int

const (
	Unknown Level = iota
	OK
	Stretched
	High
)

func (l Level) Name() string {
	return [...]string{"No data", "OK", "Stretched", "Overloaded"}[l]
}

// Key is a stable lowercase name for styling.
func (l Level) Key() string { return [...]string{"none", "ok", "stretched", "high"}[l] }

type Indicator struct {
	Key     string
	Title   string
	Value   string
	Unit    string
	Detail  string // what the value is made of
	Action  string // one concrete step when the level is not OK
	Level   Level
	Basis   string   // one line on why this matters
	Refs    []string // keys into References
	Spark   []float64
	SparkOf string // what the sparkline shows
}

type NightPoint struct {
	Night   night.Night
	Last    time.Time // last typed prompt between 18:00 and the night's end
	Prompts int
	Late    int // typed after bedtime
	Overrun bool
	Buffer  int // minutes from the last prompt to bedtime; negative past bedtime
	Dumped  bool
	Skipped bool
}

type DayPoint struct {
	Day      time.Time
	Hours    float64 // estimated hands-on hours
	Switches int
	Projects int
	Prompts  int
}

type WeekPoint struct {
	Start      time.Time
	Hours      float64
	LateNights int
}

type LoadPoint struct {
	Day  time.Time
	Load float64
}

type Tonight struct {
	Night      night.Night
	InWindDown bool
	Closed     bool
	Weekday    string
	Seen       int // evenings with prompts on this weekday, last 8 weeks
	Overruns   int
	Risk       Level
	Forecast   string
	PeakHour   string
}

type Dashboard struct {
	Now        time.Time
	Status     Level
	Headline   string
	Drivers    []Indicator
	Load       float64
	Limit      int
	Projects   []load.Entry
	Indicators []Indicator
	Tonight    Tonight
	LoadTrend  []LoadPoint
	Nights     []NightPoint // last 28, oldest first
	Days       []DayPoint   // last 14, oldest first
	Weeks      []WeekPoint  // last 8, oldest first
	Heat       Heatmap
	Weekdays   [7]WeekdayStat // Monday first, last 8 weeks
	Prompts    int            // typed prompts in the snapshot
}

type WeekdayStat struct {
	Name     string
	Seen     int // evenings with typed prompts
	Overruns int // of which past bedtime
	Latest   string
}

// Heatmap counts typed prompts by evening weekday (Monday first) and
// half-hour from 18:00 to 04:00, over the last 8 weeks.
type Heatmap struct {
	Cells   [7][HeatCols]int
	Max     int
	Bedtime [7]int // column of the declared bedtime per weekday
}

const (
	HeatCols    = 20
	gapCluster  = 30 * time.Minute
	tailCluster = 10 * time.Minute
)

var weekdays = [7]time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday, time.Sunday}

func weekdayIndex(d time.Weekday) int { return (int(d) + 6) % 7 }

// Build computes the whole dashboard as of now.
func Build(st *store.Store, s app.Settings, now time.Time) (*Dashboard, error) {
	sn, err := load.Load(st, now)
	if err != nil {
		return nil, err
	}
	lead := app.EffectiveLead(s)
	d := &Dashboard{Now: now, Limit: s.ActiveLimit, Prompts: len(sn.Prompts)}
	d.Projects, d.Load = sn.At(now, s.LoadHalfLife)

	// Load trend: the load as of the end of each of the last 28 days.
	for i := 27; i >= 0; i-- {
		day := startOfDay(now.AddDate(0, 0, -i), s.MorningHour)
		at := day.Add(24*time.Hour - time.Second)
		if at.After(now) {
			at = now
		}
		_, total := sn.At(at, s.LoadHalfLife)
		d.LoadTrend = append(d.LoadTrend, LoadPoint{Day: day, Load: total})
	}

	d.Nights = nights(st, sn, s, lead, now, 56)
	d.Days = days(sn, s, now, 56)
	d.Weeks = weeks(d.Days, d.Nights)
	d.Heat = heatmap(sn, s, lead, now)
	d.Tonight = tonight(st, d.Nights, d.Heat, s, lead, now)

	for _, np := range lastN(d.Nights, 56, now) {
		w := &d.Weekdays[weekdayIndex(np.Night.Evening.Weekday())]
		if np.Prompts == 0 {
			continue
		}
		w.Seen++
		if np.Overrun {
			w.Overruns++
		}
		if l := np.Last.Format("15:04"); w.Latest == "" || laterClock(l, w.Latest) {
			w.Latest = l
		}
	}
	for i, wd := range weekdays {
		d.Weekdays[i].Name = wd.String()
	}
	d.Indicators = indicators(st, d, s, now)
	d.status()

	// Keep only the windows the charts show.
	if len(d.Nights) > 28 {
		d.Nights = d.Nights[len(d.Nights)-28:]
	}
	if len(d.Days) > 14 {
		d.Days = d.Days[len(d.Days)-14:]
	}
	return d, nil
}

// startOfDay is the start of the "work day" containing t: days begin at the
// morning hour, so a session at 01:00 belongs to the day before.
func startOfDay(t time.Time, morningHour int) time.Time {
	t = t.Local()
	d := time.Date(t.Year(), t.Month(), t.Day(), morningHour, 0, 0, 0, time.Local)
	if t.Before(d) {
		d = d.AddDate(0, 0, -1)
	}
	return d
}

func nights(st *store.Store, sn *load.Snapshot, s app.Settings, lead int, now time.Time, n int) []NightPoint {
	cur := night.Of(now, s, lead)
	out := make([]NightPoint, 0, n)
	idx := map[string]int{}
	for i := n - 1; i >= 0; i-- {
		nt := night.ForEvening(cur.Evening.AddDate(0, 0, -i), s, lead)
		idx[nt.Key] = len(out)
		out = append(out, NightPoint{Night: nt})
	}
	first := out[0].Night.Evening.Add(18 * time.Hour)
	for _, p := range sn.Prompts {
		if p.At.Before(first) || p.At.After(now) {
			continue
		}
		nt := night.Of(p.At, s, lead)
		i, ok := idx[nt.Key]
		if !ok {
			continue
		}
		np := &out[i]
		if p.At.Before(np.Night.Evening.Add(18*time.Hour)) || !p.At.Before(eveningEnd(np.Night)) {
			continue
		}
		np.Prompts++
		if np.Night.IsLate(p.At) {
			np.Late++
		}
		if p.At.After(np.Last) {
			np.Last = p.At
		}
	}
	rows, err := st.DB.Query(`SELECT night, MAX(closed_at IS NOT NULL), MAX(skipped) FROM dumps GROUP BY night`)
	if err == nil {
		for rows.Next() {
			var k string
			var c, sk int
			if rows.Scan(&k, &c, &sk) == nil {
				if i, ok := idx[k]; ok {
					out[i].Dumped, out[i].Skipped = c == 1, sk == 1
				}
			}
		}
		rows.Close()
	}
	for i := range out {
		np := &out[i]
		if np.Prompts > 0 {
			np.Overrun = np.Late > 0
			np.Buffer = int(np.Night.Bedtime.Sub(np.Last).Minutes())
		}
	}
	return out
}

// eveningEnd is where an evening stops counting: 04:00, or the declared
// morning if that is earlier. Later prompts start the next day rather than
// extend the evening.
func eveningEnd(n night.Night) time.Time {
	cap4 := n.Evening.Add(28 * time.Hour)
	if n.End.Before(cap4) {
		return n.End
	}
	return cap4
}

func days(sn *load.Snapshot, s app.Settings, now time.Time, n int) []DayPoint {
	start := startOfDay(now, s.MorningHour).AddDate(0, 0, -(n - 1))
	out := make([]DayPoint, n)
	for i := range out {
		out[i].Day = start.AddDate(0, 0, i)
	}
	type acc struct {
		lastProj int64
		projects map[int64]bool
		clusterA time.Time
		clusterB time.Time
	}
	accs := make([]acc, n)
	for i := range accs {
		accs[i].projects = map[int64]bool{}
	}
	for _, p := range sn.Prompts {
		if p.At.Before(start) || p.At.After(now) {
			continue
		}
		i := int(startOfDay(p.At, s.MorningHour).Sub(start).Hours()/24 + 0.5)
		if i < 0 || i >= n {
			continue
		}
		a, dp := &accs[i], &out[i]
		dp.Prompts++
		if p.Project != 0 {
			if a.lastProj != 0 && a.lastProj != p.Project {
				dp.Switches++
			}
			a.lastProj = p.Project
			a.projects[p.Project] = true
		}
		switch {
		case a.clusterA.IsZero():
			a.clusterA, a.clusterB = p.At, p.At
		case p.At.Sub(a.clusterB) <= gapCluster:
			a.clusterB = p.At
		default:
			dp.Hours += (a.clusterB.Sub(a.clusterA) + tailCluster).Hours()
			a.clusterA, a.clusterB = p.At, p.At
		}
	}
	for i := range out {
		if !accs[i].clusterA.IsZero() {
			out[i].Hours += (accs[i].clusterB.Sub(accs[i].clusterA) + tailCluster).Hours()
		}
		out[i].Projects = len(accs[i].projects)
	}
	return out
}

// weeks groups by Monday-starting weeks; the last one is the current week.
func weeks(ds []DayPoint, ns []NightPoint) []WeekPoint {
	var out []WeekPoint
	idx := map[time.Time]int{}
	key := func(t time.Time) time.Time {
		d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local)
		return d.AddDate(0, 0, -weekdayIndex(d.Weekday()))
	}
	for _, d := range ds {
		k := key(d.Day)
		i, ok := idx[k]
		if !ok {
			i = len(out)
			idx[k] = i
			out = append(out, WeekPoint{Start: k})
		}
		out[i].Hours += d.Hours
	}
	for _, n := range ns {
		if i, ok := idx[key(n.Night.Evening)]; ok && n.Overrun {
			out[i].LateNights++
		}
	}
	if len(out) > 8 {
		out = out[len(out)-8:]
	}
	return out
}

func heatmap(sn *load.Snapshot, s app.Settings, lead int, now time.Time) Heatmap {
	var h Heatmap
	since := now.AddDate(0, 0, -56)
	for _, p := range sn.Prompts {
		if p.At.Before(since) {
			continue
		}
		n := night.Of(p.At, s, lead)
		start := n.Evening.Add(18 * time.Hour)
		col := int(p.At.Sub(start) / (30 * time.Minute))
		if col < 0 || col >= HeatCols {
			continue
		}
		r := weekdayIndex(n.Evening.Weekday())
		h.Cells[r][col]++
		if h.Cells[r][col] > h.Max {
			h.Max = h.Cells[r][col]
		}
	}
	ref := night.Of(now, s, lead).Evening
	for r, wd := range weekdays {
		off := (int(wd) - int(ref.Weekday()) + 7) % 7
		n := night.ForEvening(ref.AddDate(0, 0, off), s, lead)
		h.Bedtime[r] = int(n.Bedtime.Sub(n.Evening.Add(18*time.Hour)) / (30 * time.Minute))
	}
	return h
}

func tonight(st *store.Store, ns []NightPoint, h Heatmap, s app.Settings, lead int, now time.Time) Tonight {
	n := night.Upcoming(now, s, lead)
	t := Tonight{Night: n, InWindDown: n.InWindDown(now), Closed: st.NightClosed(n.Key), Weekday: n.Evening.Weekday().String()}
	for _, np := range ns {
		if np.Night.Key == n.Key || np.Night.Evening.Weekday() != n.Evening.Weekday() || np.Prompts == 0 {
			continue
		}
		t.Seen++
		if np.Overrun {
			t.Overruns++
		}
	}
	switch {
	case t.Seen < 2:
		t.Risk = Unknown
		t.Forecast = fmt.Sprintf("Not enough %s evenings with prompts yet to see a pattern.", t.Weekday)
	default:
		rate := float64(t.Overruns) / float64(t.Seen)
		t.Risk = OK
		if rate >= 0.5 {
			t.Risk = High
		} else if rate >= 0.25 {
			t.Risk = Stretched
		}
		t.Forecast = fmt.Sprintf("On %s evenings you worked past bedtime %d of the last %d times.", t.Weekday, t.Overruns, t.Seen)
	}
	// The latest half hour with typed prompts on this weekday.
	r := weekdayIndex(n.Evening.Weekday())
	for c := HeatCols - 1; c > h.Bedtime[r]; c-- {
		if h.Cells[r][c] > 0 {
			t.PeakHour = n.Evening.Add(18*time.Hour + time.Duration(c)*30*time.Minute).Format("15:04")
			break
		}
	}
	return t
}

// laterClock compares evening clock times where 00:00-11:59 is after 12:00-23:59.
func laterClock(a, b string) bool {
	norm := func(c string) string {
		if c < "12:00" {
			return "x" + c
		}
		return c
	}
	return norm(a) > norm(b)
}

func indicators(st *store.Store, d *Dashboard, s app.Settings, now time.Time) []Indicator {
	var out []Indicator
	limit := float64(max(s.ActiveLimit, 1))

	// 1. Estimated cognitive load.
	{
		ind := Indicator{Key: "load", Title: "Estimated cognitive load", Value: strconv.FormatFloat(d.Load, 'f', 1, 64),
			Unit: "projects", Refs: []string{"leroy2009", "cowan2001", "masicampo2011"},
			Basis:   "Unfinished work keeps claiming attention after you switch away from it, and working memory holds only a few items at once.",
			SparkOf: "load, last 28 days"}
		ind.Detail = fmt.Sprintf("Weighted count of the projects you carry, against your declared limit of %d.", s.ActiveLimit)
		switch {
		case d.Load <= limit:
			ind.Level = OK
		case d.Load <= limit*1.5:
			ind.Level = Stretched
		default:
			ind.Level = High
		}
		if ind.Level != OK {
			ind.Action = fmt.Sprintf("Park or close projects worth %.1f to get back to your limit.", d.Load-limit)
		}
		for _, p := range d.LoadTrend {
			ind.Spark = append(ind.Spark, p.Load)
		}
		out = append(out, ind)
	}

	last7 := lastN(d.Nights, 7, now)
	last14 := lastN(d.Nights, 14, now)
	last28 := lastN(d.Nights, 28, now)

	// 2. Nights past bedtime.
	{
		late := 0
		for _, n := range last7 {
			if n.Overrun {
				late++
			}
		}
		ind := Indicator{Key: "late", Title: "Nights past bedtime", Value: strconv.Itoa(late), Unit: "of last 7",
			Refs:    []string{"harvey2002", "windred2024"},
			Basis:   "Working up to bedtime keeps the mind active when it should be winding down, a known path to poor sleep.",
			Detail:  "Evenings with a prompt you typed after your declared bedtime.",
			SparkOf: "prompts after bedtime, last 28 nights"}
		switch {
		case late <= 1:
			ind.Level = OK
		case late <= 3:
			ind.Level = Stretched
		default:
			ind.Level = High
		}
		if ind.Level != OK {
			ind.Action = "Tonight's wind-down starts at " + d.Tonight.Night.WindDown.Format("15:04") + "."
		}
		for _, n := range last28 {
			ind.Spark = append(ind.Spark, float64(n.Late))
		}
		out = append(out, ind)
	}

	// 3. Wind-down buffer.
	{
		var buf []float64
		for _, n := range last14 {
			if n.Prompts > 0 {
				buf = append(buf, float64(n.Buffer))
			}
		}
		ind := Indicator{Key: "buffer", Title: "Wind-down buffer", Unit: "before bedtime",
			Refs:    []string{"harvey2002", "scullin2018"},
			Basis:   "A gap between the last work and sleep leaves room to unload the mind; writing down tomorrow's tasks before bed helped people fall asleep faster.",
			Detail:  "Median time between your last typed prompt and bedtime, over evenings with prompts in the last 14 days.",
			SparkOf: "minutes before bedtime, last 28 nights"}
		if len(buf) < 3 {
			ind.Value, ind.Level = "–", Unknown
			ind.Detail = "Fewer than three evenings with prompts in the last 14 days."
		} else {
			m := median(buf)
			ind.Value = minutes(m)
			if m < 0 {
				ind.Unit = "past bedtime"
			}
			switch {
			case m >= 60:
				ind.Level = OK
			case m >= 0:
				ind.Level = Stretched
			default:
				ind.Level = High
			}
			if ind.Level != OK {
				ind.Action = "Aim for the last prompt an hour before bedtime; the dump closes the evening."
			}
		}
		for _, n := range last28 {
			if n.Prompts > 0 {
				ind.Spark = append(ind.Spark, float64(n.Buffer))
			}
		}
		out = append(out, ind)
	}

	// 4. Stop-time regularity.
	{
		var stops, wkday, wkend []float64
		for _, n := range last28 {
			if n.Prompts == 0 {
				continue
			}
			m := n.Last.Sub(n.Night.Evening).Minutes()
			stops = append(stops, m)
			if wd := n.Night.Evening.Weekday(); wd == time.Friday || wd == time.Saturday {
				wkend = append(wkend, m)
			} else {
				wkday = append(wkday, m)
			}
		}
		ind := Indicator{Key: "regularity", Title: "Stop-time regularity", Unit: "spread",
			Refs:    []string{"phillips2017", "windred2024", "wittmann2006"},
			Basis:   "Irregular sleep timing is linked to worse performance and health, more strongly than sleep length in a large cohort.",
			Detail:  "Standard deviation of the time of your last typed prompt, over evenings with prompts in the last 28 days.",
			SparkOf: "stop time, last 28 nights"}
		if len(stops) < 5 {
			ind.Value, ind.Level = "–", Unknown
			ind.Detail = "Fewer than five evenings with prompts in the last 28 days."
		} else {
			sd := stddev(stops)
			ind.Value = "±" + minutes(sd)
			switch {
			case sd <= 45:
				ind.Level = OK
			case sd <= 90:
				ind.Level = Stretched
			default:
				ind.Level = High
			}
			if len(wkday) >= 2 && len(wkend) >= 1 {
				shift := mean(wkend) - mean(wkday)
				ind.Detail += fmt.Sprintf(" Weekend evenings end %s %s than weekday ones.", minutes(math.Abs(shift)), map[bool]string{true: "later", false: "earlier"}[shift >= 0])
			}
			if ind.Level != OK {
				ind.Action = "A fixed stop time matters more than an early one."
			}
		}
		for _, v := range stops {
			ind.Spark = append(ind.Spark, v)
		}
		out = append(out, ind)
	}

	last14d := d.Days
	if len(last14d) > 14 {
		last14d = last14d[len(last14d)-14:]
	}

	// 5. Context switching.
	{
		var sw []float64
		var projects float64
		for _, dp := range last14d {
			if dp.Prompts > 0 {
				sw = append(sw, float64(dp.Switches))
				projects += float64(dp.Projects)
			}
		}
		ind := Indicator{Key: "switching", Title: "Context switching", Unit: "switches a day",
			Refs:    []string{"leroy2009", "mark2008"},
			Basis:   "Each switch leaves attention residue behind; interrupted work gets done faster but with more stress and frustration.",
			Detail:  "Average number of times a day your typed prompts moved to another project, on active days of the last 14.",
			SparkOf: "switches per day, last 14 days"}
		if len(sw) == 0 {
			ind.Value, ind.Level = "–", Unknown
		} else {
			a := mean(sw)
			ind.Value = strconv.FormatFloat(a, 'f', 1, 64)
			ind.Detail += fmt.Sprintf(" %.1f projects a day on average.", projects/float64(len(sw)))
			switch {
			case a <= 4:
				ind.Level = OK
			case a <= 10:
				ind.Level = Stretched
			default:
				ind.Level = High
			}
			if ind.Level != OK {
				ind.Action = "Batch work per project: one project per morning or afternoon."
			}
		}
		for _, dp := range last14d {
			ind.Spark = append(ind.Spark, float64(dp.Switches))
		}
		out = append(out, ind)
	}

	// 6. Hands-on hours.
	{
		var h float64
		for _, dp := range lastNDays(d.Days, 7) {
			h += dp.Hours
		}
		ind := Indicator{Key: "hours", Title: "Hands-on hours", Value: strconv.FormatFloat(h, 'f', 0, 64), Unit: "h, last 7 days",
			Refs:    []string{"kivimaki2015"},
			Basis:   "Working 55 hours a week or more is associated with higher risk of stroke and coronary heart disease.",
			Detail:  "Estimated from bursts of typed prompts across all agents (gaps under 30 minutes join a burst). Agent time without you is not counted.",
			SparkOf: "hours per week, last 8 weeks"}
		switch {
		case h <= 45:
			ind.Level = OK
		case h <= 55:
			ind.Level = Stretched
		default:
			ind.Level = High
		}
		if ind.Level != OK {
			ind.Action = "Plan at least one agent-free day this week."
		}
		for _, w := range d.Weeks {
			ind.Spark = append(ind.Spark, w.Hours)
		}
		out = append(out, ind)
	}

	// 7. Recovery days.
	{
		free := 0
		for _, dp := range last14d {
			if dp.Prompts == 0 {
				free++
			}
		}
		ind := Indicator{Key: "recovery", Title: "Recovery days", Value: strconv.Itoa(free), Unit: "of last 14 days",
			Refs:    []string{"sonnentag2007"},
			Basis:   "Psychological detachment from work during time off is one of the main recovery experiences protecting well-being.",
			Detail:  "Days without a single prompt you typed, in any agent.",
			SparkOf: "prompts per day, last 14 days"}
		switch {
		case free >= 4:
			ind.Level = OK
		case free >= 2:
			ind.Level = Stretched
		default:
			ind.Level = High
		}
		if ind.Level != OK {
			ind.Action = "Pick a day this week with no agent sessions at all."
		}
		for _, dp := range last14d {
			ind.Spark = append(ind.Spark, float64(dp.Prompts))
		}
		out = append(out, ind)
	}

	// 8. Open loops.
	{
		stale := 0
		for _, e := range d.Projects {
			if e.State == "active" && e.Days > 14 {
				stale++
			}
		}
		first, decisions, _ := st.OpenItems(now)
		items := len(decisions)
		if first != nil {
			items++
		}
		n := stale + items
		ind := Indicator{Key: "loops", Title: "Open loops", Value: strconv.Itoa(n), Unit: "undecided",
			Refs:   []string{"masicampo2011"},
			Basis:  "Unfinished goals intrude on thought until there is a plan for them; making the plan is enough to release them.",
			Detail: fmt.Sprintf("%s idle for over 14 days with no park or kill decision, and %s from dumps.", count(stale, "project"), count(items, "open item"))}
		switch {
		case n <= 2:
			ind.Level = OK
		case n <= 5:
			ind.Level = Stretched
		default:
			ind.Level = High
		}
		if ind.Level != OK {
			ind.Action = "Decide on the idle projects in the ledger: park with a restart condition, or kill."
		}
		out = append(out, ind)
	}
	return out
}

// status combines the indicators: any High in a core indicator, or three
// High anywhere, is Overloaded; any High or two Stretched is Stretched.
func (d *Dashboard) status() {
	core := map[string]bool{"load": true, "late": true, "hours": true, "recovery": true}
	high, highCore, stretched := 0, 0, 0
	for _, ind := range d.Indicators {
		switch ind.Level {
		case High:
			high++
			if core[ind.Key] {
				highCore++
			}
			d.Drivers = append(d.Drivers, ind)
		}
	}
	for _, ind := range d.Indicators {
		if ind.Level == Stretched {
			stretched++
			d.Drivers = append(d.Drivers, ind)
		}
	}
	switch {
	case highCore > 0 || high >= 3:
		d.Status = High
		d.Headline = "Overloaded"
	case high > 0 || stretched >= 2:
		d.Status = Stretched
		d.Headline = "Stretched"
	default:
		d.Status = OK
		d.Headline = "Sustainable pace"
	}
	if len(d.Drivers) > 3 {
		d.Drivers = d.Drivers[:3]
	}
}

// lastN returns the last n nights that have ended by now.
func lastN(ns []NightPoint, n int, now time.Time) []NightPoint {
	for len(ns) > 0 && ns[len(ns)-1].Night.End.After(now) {
		ns = ns[:len(ns)-1]
	}
	if len(ns) > n {
		return ns[len(ns)-n:]
	}
	return ns
}

func lastNDays(ds []DayPoint, n int) []DayPoint {
	if len(ds) > n {
		return ds[len(ds)-n:]
	}
	return ds
}

func mean(v []float64) float64 {
	var s float64
	for _, x := range v {
		s += x
	}
	return s / float64(len(v))
}

func stddev(v []float64) float64 {
	m := mean(v)
	var s float64
	for _, x := range v {
		s += (x - m) * (x - m)
	}
	return math.Sqrt(s / float64(len(v)))
}

func median(v []float64) float64 {
	c := append([]float64(nil), v...)
	sort.Float64s(c)
	if len(c)%2 == 1 {
		return c[len(c)/2]
	}
	return (c[len(c)/2-1] + c[len(c)/2]) / 2
}

// minutes formats a duration in minutes as "1 h 20 min" or "45 min".
func minutes(m float64) string {
	m = math.Abs(m)
	h := int(m) / 60
	r := int(m) % 60
	switch {
	case h == 0:
		return strconv.Itoa(r) + " min"
	case r == 0:
		return strconv.Itoa(h) + " h"
	}
	return fmt.Sprintf("%d h %02d", h, r)
}

func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
