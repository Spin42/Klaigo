// Package web serves klaigo's local pages on 127.0.0.1: the dashboard, the
// project board, the brain dump, the morning view, the method and settings.
package web

import (
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"embed"
	"encoding/hex"
	"html/template"
	"log"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/spin42/klaigo/internal/app"
	"github.com/spin42/klaigo/internal/load"
	"github.com/spin42/klaigo/internal/metrics"
	"github.com/spin42/klaigo/internal/night"
	"github.com/spin42/klaigo/internal/store"
)

//go:embed templates/*.html
var files embed.FS

// app.css is built by Tailwind from assets/input.css (make css).
//
//go:embed static/app.css
var appCSS []byte

const cookieName = "klaigo"

// HealthBody identifies the klaigo daemon serving this data directory, so
// a klaigo of another user or data directory on the same port is told apart.
func HealthBody() string {
	sum := sha256.Sum256([]byte(app.Home()))
	return "klaigo ok " + hex.EncodeToString(sum[:6]) + "\n"
}

// SkipFunc records "not tonight" for a night.
type SkipFunc func(st *store.Store, nightKey string, now time.Time, via string) error

type Server struct {
	st    *store.Store
	token string
	port  int
	skip  SkipFunc
	t     *template.Template
	mux   *http.ServeMux
}

func New(st *store.Store, token string, port int, skip SkipFunc) *Server {
	s := &Server{st: st, token: token, port: port, skip: skip, mux: http.NewServeMux()}
	health := HealthBody()
	s.t = template.Must(template.New("").Funcs(template.FuncMap{
		"hm":        func(t time.Time) string { return t.Format("15:04") },
		"day":       func(t time.Time) string { return t.Format("Mon 2 Jan") },
		"ago":       ago,
		"f0":        func(f float64) string { return strconv.FormatFloat(f, 'f', 0, 64) },
		"f1":        func(f float64) string { return strconv.FormatFloat(f, 'f', 1, 64) },
		"f2":        func(f float64) string { return strconv.FormatFloat(f, 'f', 2, 64) },
		"pct100":    func(f float64) int { return int(math.Round(math.Max(0, math.Min(1, f)) * 100)) },
		"join":      strings.Join,
		"lower":     strings.ToLower,
		"thousands": thousands,
		"split":     func(s string) []string { return strings.FieldsFunc(s, func(r rune) bool { return r == ',' }) },
		"icon":      icon,
		"levelIcon": levelIcon,
		"spark":     func(v []float64) template.HTML { return Sparkline(v, 0) },
		"ref":       func(k string) metrics.Reference { return metrics.References[k] },
	}).ParseFS(files, "templates/*.html"))

	s.mux.HandleFunc("GET /static/app.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(appCSS)
	})
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(health)) })
	s.mux.HandleFunc("GET /k/{token}/{page...}", s.login)
	s.mux.HandleFunc("GET /{$}", s.auth(s.home))
	s.mux.HandleFunc("GET /home", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/", http.StatusSeeOther) })
	s.mux.HandleFunc("GET /dump", s.auth(s.dumpPage))
	s.mux.HandleFunc("POST /dump", s.auth(s.dumpSave))
	s.mux.HandleFunc("POST /skip", s.auth(s.skipTonight))
	s.mux.HandleFunc("GET /morning", s.auth(s.morningPage))
	s.mux.HandleFunc("POST /items/{id}", s.auth(s.itemResolve))
	s.mux.HandleFunc("GET /projects", s.auth(s.projectsPage))
	s.mux.HandleFunc("POST /projects/{id}", s.auth(s.projectAction))
	s.mux.HandleFunc("GET /history", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/#patterns", http.StatusSeeOther) })
	s.mux.HandleFunc("GET /method", s.auth(s.methodPage))
	s.mux.HandleFunc("GET /settings", s.auth(s.settingsPage))
	s.mux.HandleFunc("POST /settings", s.auth(s.settingsSave))
	s.mux.HandleFunc("POST /wipe", s.auth(s.wipe))
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Only loopback host names: a DNS-rebinding page arrives with its own host.
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	if host != "127.0.0.1" && host != "localhost" {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'unsafe-inline'; img-src 'self' data:")
	s.mux.ServeHTTP(w, r)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if subtle.ConstantTimeCompare([]byte(r.PathValue("token")), []byte(s.token)) != 1 {
		http.Error(w, "this link is out of date; run: klaigo open", http.StatusForbidden)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: s.token, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: 400 * 24 * 3600})
	http.Redirect(w, r, "/"+r.PathValue("page"), http.StatusSeeOther)
}

func (s *Server) auth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(cookieName)
		if err != nil || subtle.ConstantTimeCompare([]byte(c.Value), []byte(s.token)) != 1 {
			http.Error(w, "open klaigo from its notification or run: klaigo open", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodPost {
			if o := r.Header.Get("Origin"); o != "" && o != "null" &&
				o != "http://127.0.0.1:"+strconv.Itoa(s.port) && o != "http://localhost:"+strconv.Itoa(s.port) {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			if err := r.ParseForm(); err != nil {
				http.Error(w, "bad form", http.StatusBadRequest)
				return
			}
		}
		h(w, r)
	}
}

func (s *Server) render(w http.ResponseWriter, name string, data map[string]any) {
	data["Page"] = name
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.t.ExecuteTemplate(w, name+".html", data); err != nil {
		log.Printf("render %s: %v", name, err)
	}
}

func (s *Server) tonight(now time.Time) (app.Settings, night.Night) {
	cfg := app.LoadSettings()
	return cfg, night.Upcoming(now, cfg, app.EffectiveLead(cfg))
}

// ---- home

func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	now := app.Now()
	cfg := app.LoadSettings()
	d, err := metrics.Build(s.st, cfg, now)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	var loadInd metrics.Indicator
	var others []metrics.Indicator
	for _, ind := range d.Indicators {
		if ind.Key == "load" {
			loadInd = ind
		} else {
			others = append(others, ind)
		}
	}
	top := d.Projects
	if len(top) > 5 {
		top = top[:5]
	}
	scale := math.Max(float64(cfg.ActiveLimit)*2, d.Load*1.1)
	countdown := ""
	if wd := d.Tonight.Night.WindDown; wd.After(now) {
		countdown = "in " + span(wd.Sub(now))
	} else if d.Tonight.InWindDown {
		countdown = "now"
	}
	var harnesses []string
	for _, src := range []struct{ name, label string }{{"claude", "Claude Code"}, {"codex", "Codex"}, {"hermes", "Hermes"}} {
		var n int
		_ = s.st.DB.QueryRow(`SELECT COUNT(*) FROM sessions WHERE harness = ?`, src.name).Scan(&n)
		if n > 0 {
			harnesses = append(harnesses, src.label)
		}
	}
	s.render(w, "home", map[string]any{
		"Welcome": s.welcome(d),
		"Title":   "Dashboard", "D": d, "LoadInd": loadInd, "Others": others, "Top": top,
		"Today":      now.Format("Monday 2 January"),
		"Sources":    strings.Join(harnesses, ", "),
		"StatusLine": statusLine(d),
		"Countdown":  countdown,
		"GaugePct":   int(math.Min(100, d.Load/scale*100)),
		"LimitPct":   int(float64(cfg.ActiveLimit) / scale * 100),
		"LoadChart":  LoadChart(d.LoadTrend, float64(cfg.ActiveLimit)),
		"StopChart":  StopChart(d.Nights),
		"HeatChart":  Heatmap(d.Heat),
		"WeekChart":  WeekBars(d.Weeks),
		"DayChart":   DayBars(d.Days),
	})
}

type welcome struct {
	Sources  []source
	Since    time.Time
	Days     int
	Stale    int
	Projects int
}

type source struct {
	Label   string
	Prompts int
}

// welcome is shown until the first dump is written: what klaigo read and
// where to start. nil afterwards.
func (s *Server) welcome(d *metrics.Dashboard) *welcome {
	var dumps int
	_ = s.st.DB.QueryRow(`SELECT COUNT(*) FROM dumps WHERE closed_at IS NOT NULL`).Scan(&dumps)
	if dumps > 0 {
		return nil
	}
	wl := &welcome{Projects: len(d.Projects)}
	labels := map[string]string{"claude": "Claude Code", "codex": "Codex", "hermes": "Hermes"}
	rows, err := s.st.DB.Query(`SELECT harness, COUNT(*), MIN(ts) FROM messages WHERE kind = 'human' GROUP BY harness ORDER BY COUNT(*) DESC`)
	if err == nil {
		for rows.Next() {
			var h string
			var n int
			var since int64
			if rows.Scan(&h, &n, &since) == nil {
				wl.Sources = append(wl.Sources, source{labels[h], n})
				if t := time.Unix(since, 0); wl.Since.IsZero() || t.Before(wl.Since) {
					wl.Since = t
				}
			}
		}
		rows.Close()
	}
	if !wl.Since.IsZero() {
		wl.Days = int(d.Now.Sub(wl.Since).Hours()/24) + 1
	}
	for _, e := range d.Projects {
		if e.State == "active" && e.Days > 14 {
			wl.Stale++
		}
	}
	return wl
}

func statusLine(d *metrics.Dashboard) string {
	n := 0
	for _, ind := range d.Indicators {
		if ind.Level == metrics.Stretched || ind.Level == metrics.High {
			n++
		}
	}
	switch n {
	case 0:
		return "All 8 indicators are in their OK range."
	case 1:
		return "1 of 8 indicators is outside its OK range."
	}
	return strconv.Itoa(n) + " of 8 indicators are outside their OK range. The main ones:"
}

func thousands(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func span(d time.Duration) string {
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	if h == 0 {
		return strconv.Itoa(m) + " min"
	}
	return strconv.Itoa(h) + " h " + strconv.Itoa(m) + " min"
}

func (s *Server) methodPage(w http.ResponseWriter, r *http.Request) {
	var refs []metrics.Reference
	for _, k := range metrics.RefOrder {
		refs = append(refs, metrics.References[k])
	}
	s.render(w, "method", map[string]any{"Title": "How it works", "Methods": metrics.Methods, "Refs": refs,
		"OK": metrics.OK, "Stretched": metrics.Stretched, "High": metrics.High})
}

// ---- dump

type dumpRow struct {
	ID      int64
	Opened  int64
	Closed  sql.NullInt64
	Skipped bool
	Body    string
}

func (s *Server) dumpPage(w http.ResponseWriter, r *http.Request) {
	now := app.Now()
	cfg, n := s.tonight(now)
	if s.st.NightClosed(n.Key) {
		s.render(w, "closed", s.closedData(n.Key))
		return
	}
	var d dumpRow
	err := s.st.DB.QueryRow(`SELECT id, opened_at FROM dumps WHERE night = ? AND closed_at IS NULL AND skipped = 0
ORDER BY id DESC LIMIT 1`, n.Key).Scan(&d.ID, &d.Opened)
	if err == sql.ErrNoRows {
		res, err := s.st.DB.Exec(`INSERT INTO dumps(night, opened_at) VALUES (?, ?)`, n.Key, now.Unix())
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		d.ID, _ = res.LastInsertId()
		d.Opened = now.Unix()
		_ = s.st.Event(now, "dump_opened", "", "", map[string]any{"night": n.Key})
	}
	ps, _ := s.st.Projects(now.AddDate(0, 0, -14))
	s.render(w, "dump", map[string]any{
		"Night": n, "DumpID": d.ID, "Elapsed": now.Unix() - d.Opened, "Projects": activeOnly(ps), "Bedtime": n.Bedtime,
		"Lead": app.EffectiveLead(cfg),
	})
}

func activeOnly(ps []store.Project) []store.Project {
	var out []store.Project
	for _, p := range ps {
		if p.State == "active" {
			out = append(out, p)
		}
	}
	return out
}

func (s *Server) dumpSave(w http.ResponseWriter, r *http.Request) {
	now := app.Now()
	_, n := s.tonight(now)
	id, _ := strconv.ParseInt(r.FormValue("dump"), 10, 64)
	var opened int64
	if s.st.DB.QueryRow(`SELECT opened_at FROM dumps WHERE id = ? AND closed_at IS NULL`, id).Scan(&opened) != nil {
		http.Redirect(w, r, "/dump", http.StatusSeeOther)
		return
	}
	body := strings.TrimSpace(r.FormValue("body"))
	err := s.st.Tx(func(st *store.Store) error {
		if _, err := st.DB.Exec(`UPDATE dumps SET body = ?, closed_at = ? WHERE id = ?`, body, now.Unix(), id); err != nil {
			return err
		}
		add := func(kind, text string, project int64) error {
			text = strings.TrimSpace(text)
			if text == "" {
				return nil
			}
			_, err := st.DB.Exec(`INSERT INTO items(dump_id, kind, text, project_id, created_at) VALUES (?, ?, ?, ?, ?)`,
				id, kind, text, store.NullID(project), now.Unix())
			return err
		}
		fp, _ := strconv.ParseInt(r.FormValue("first_project"), 10, 64)
		if err := add("first_step", r.FormValue("first_step"), fp); err != nil {
			return err
		}
		for i := 1; i <= 3; i++ {
			if err := add("decision", r.FormValue("decision"+strconv.Itoa(i)), 0); err != nil {
				return err
			}
		}
		// Duration and size only: the text itself is never logged.
		return st.Event(now, "dump_closed", "", "", map[string]any{
			"night": n.Key, "seconds": now.Unix() - opened, "chars": len([]rune(body)),
		})
	})
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	http.Redirect(w, r, "/dump", http.StatusSeeOther)
}

func (s *Server) closedData(nightKey string) map[string]any {
	var first string
	var skipped bool
	_ = s.st.DB.QueryRow(`SELECT MAX(skipped) FROM dumps WHERE night = ?`, nightKey).Scan(&skipped)
	_ = s.st.DB.QueryRow(`SELECT i.text FROM items i JOIN dumps d ON d.id = i.dump_id
WHERE d.night = ? AND i.kind = 'first_step' ORDER BY i.id DESC LIMIT 1`, nightKey).Scan(&first)
	return map[string]any{"First": first, "Skipped": skipped}
}

func (s *Server) skipTonight(w http.ResponseWriter, r *http.Request) {
	now := app.Now()
	_, n := s.tonight(now)
	if err := s.skip(s.st, n.Key, now, "web"); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	http.Redirect(w, r, "/dump", http.StatusSeeOther)
}

// ---- morning

func (s *Server) morningPage(w http.ResponseWriter, r *http.Request) {
	now := app.Now()
	cfg := app.LoadSettings()
	first, decisions, _ := s.st.OpenItems(now)
	if key := night.MorningKey(now, cfg); key != "" && (first != nil || len(decisions) > 0) {
		if ok, _ := s.st.Claim("morning:"+key, "web", now); ok {
			_ = s.st.Event(now, "morning_shown", "", "", map[string]any{"via": "web"})
		}
	}
	s.render(w, "morning", map[string]any{"Title": "Morning", "First": first, "Decisions": decisions, "Today": now.Format("Monday 2 January")})
}

func (s *Server) itemResolve(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	res := r.FormValue("resolution")
	if res != "done" && res != "dropped" {
		http.Error(w, "bad resolution", 400)
		return
	}
	now := app.Now()
	_, _ = s.st.DB.Exec(`UPDATE items SET resolved_at = ?, resolution = ? WHERE id = ? AND resolved_at IS NULL`, now.Unix(), res, id)
	_ = s.st.Event(now, "item_"+res, "", "", map[string]any{"item": id})
	back := r.FormValue("back")
	if back != "/" {
		back = "/morning"
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// ---- projects

type column struct {
	Key, Title, Hint string
	Cards            []load.Entry
}

func (s *Server) projectsPage(w http.ResponseWriter, r *http.Request) {
	now := app.Now()
	cfg := app.LoadSettings()
	entries, total, err := load.Compute(s.st, cfg.LoadHalfLife, now)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	var cols []column
	byKey := map[string]int{}
	for _, c := range load.Columns {
		byKey[c.Key] = len(cols)
		cols = append(cols, column{Key: c.Key, Title: c.Title, Hint: c.Hint})
	}
	active, stale := 0, 0
	for _, e := range entries {
		i := byKey[e.Column()]
		cols[i].Cards = append(cols[i].Cards, e)
		if e.State == "active" {
			active++
			if e.Days > 14 {
				stale++
			}
		}
	}
	var decided []load.Entry
	board := cols[:0]
	for _, c := range cols {
		if c.Key == "decided" {
			decided = c.Cards
			continue
		}
		board = append(board, c)
	}
	s.render(w, "projects", map[string]any{"Title": "Projects", "Wide": true, "Columns": board, "Decided": decided, "All": entries, "Total": total,
		"Active": active, "Stale": stale, "Limit": cfg.ActiveLimit})
}

func (s *Server) projectAction(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	now := app.Now()
	note := strings.TrimSpace(r.FormValue("note"))
	var err error
	switch r.FormValue("action") {
	case "rename":
		if l := strings.TrimSpace(r.FormValue("label")); l != "" {
			_, err = s.st.DB.Exec(`UPDATE projects SET label = ? WHERE id = ?`, l, id)
		}
	case "active":
		err = s.st.SetProjectState(id, "active", "", now)
	case "parked":
		err = s.st.SetProjectState(id, "parked", note, now)
	case "killed":
		err = s.st.SetProjectState(id, "killed", note, now)
	case "done":
		err = s.st.SetProjectState(id, "done", note, now)
	case "merge":
		into, _ := strconv.ParseInt(r.FormValue("into"), 10, 64)
		if into != 0 {
			err = s.st.MergeProject(id, into, now)
		}
	default:
		http.Error(w, "unknown action", 400)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	http.Redirect(w, r, "/projects", http.StatusSeeOther)
}

// ---- settings

func (s *Server) settingsPage(w http.ResponseWriter, r *http.Request) {
	cfg := app.LoadSettings()
	p, _ := app.LoadPolicy()
	s.render(w, "settings", map[string]any{"S": cfg, "Derived": p.LeadMinutes, "Saved": r.URL.Query().Get("saved") != "",
		"Wiped": r.URL.Query().Get("wiped") != "", "Error": r.URL.Query().Get("error")})
}

func (s *Server) settingsSave(w http.ResponseWriter, r *http.Request) {
	cfg := app.LoadSettings()
	wd, we := strings.TrimSpace(r.FormValue("bedtime_weekday")), strings.TrimSpace(r.FormValue("bedtime_weekend"))
	if !night.ValidClock(wd) || !night.ValidClock(we) {
		http.Redirect(w, r, "/settings?error=Bedtimes+use+HH:MM", http.StatusSeeOther)
		return
	}
	cfg.BedtimeWeekday, cfg.BedtimeWeekend = wd, we
	cfg.LeadMinutes = clampInt(r.FormValue("lead_minutes"), 0, 180)
	cfg.MorningHour = clampInt(r.FormValue("morning_hour"), 3, 11)
	cfg.ActiveLimit = clampInt(r.FormValue("active_limit"), 1, 50)
	cfg.DumpRetention = clampInt(r.FormValue("dump_retention_days"), 1, 3650)
	cfg.LoadHalfLife = clampInt(r.FormValue("load_half_life_days"), 1, 60)
	cfg.WindDown = r.FormValue("wind_down") == "on"
	cfg.Steering = r.FormValue("steering") == "on"
	cfg.Desktop = r.FormValue("desktop") == "on"
	if err := app.SaveSettings(cfg); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	_ = s.st.Event(app.Now(), "settings_saved", "", "", map[string]any{"wind_down": cfg.WindDown, "steering": cfg.Steering})
	http.Redirect(w, r, "/settings?saved=1", http.StatusSeeOther)
}

func (s *Server) wipe(w http.ResponseWriter, r *http.Request) {
	_ = s.st.Tx(func(st *store.Store) error {
		if _, err := st.DB.Exec(`DELETE FROM items`); err != nil {
			return err
		}
		_, err := st.DB.Exec(`DELETE FROM dumps`)
		return err
	})
	_, _ = s.st.DB.Exec(`VACUUM`)
	_ = s.st.Event(app.Now(), "dumps_wiped", "", "", nil)
	http.Redirect(w, r, "/settings?wiped=1", http.StatusSeeOther)
}

func clampInt(v string, lo, hi int) int {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < lo {
		return lo
	}
	if n > hi {
		return hi
	}
	return n
}

func ago(t time.Time) string {
	d := app.Now().Sub(t)
	switch {
	case d < time.Hour:
		return strconv.Itoa(int(d.Minutes())) + " min ago"
	case d < 48*time.Hour:
		return strconv.Itoa(int(d.Hours())) + " h ago"
	default:
		return strconv.Itoa(int(d.Hours()/24)) + " days ago"
	}
}
