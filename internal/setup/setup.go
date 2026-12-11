// Package setup is klaigo's first run: it finds the agents on this machine,
// reads their history, asks for bedtimes, shows what the history says,
// connects the agents with consent and starts the local dashboard.
package setup

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/klaigo/klaigo/internal/app"
	"github.com/klaigo/klaigo/internal/daemon"
	"github.com/klaigo/klaigo/internal/ingest"
	"github.com/klaigo/klaigo/internal/install"
	"github.com/klaigo/klaigo/internal/load"
	"github.com/klaigo/klaigo/internal/metrics"
	"github.com/klaigo/klaigo/internal/night"
	"github.com/klaigo/klaigo/internal/store"
)

type wizard struct {
	in          *bufio.Reader
	out         io.Writer
	interactive bool
	yes         bool
}

func Run(args []string) error {
	fs := flag.NewFlagSet("setup", flag.ExitOnError)
	yes := fs.Bool("yes", false, "accept every default without asking")
	weekday := fs.String("bedtime", "", "bedtime on Sunday to Thursday nights, HH:MM")
	weekend := fs.String("weekend-bedtime", "", "bedtime on Friday and Saturday nights, HH:MM")
	harness := fs.String("harness", "", "agents to connect: comma-separated claude, codex, hermes (default: every one found)")
	noHooks := fs.Bool("no-hooks", false, "do not connect any agent; only read history and serve the dashboard")
	noService := fs.Bool("no-service", false, "do not register the daemon to start at login")
	noOpen := fs.Bool("no-open", false, "do not open the dashboard in a browser")
	pretrust := fs.Bool("codex-pretrust", false, "with --yes: mark klaigo's Codex hooks as trusted")
	serviceOnly := fs.Bool("service-only", false, "only register the daemon to start at login (for a host whose agents run in a container)")
	_ = fs.Parse(args)

	bin, err := os.Executable()
	if err != nil {
		return err
	}
	if r, err := filepath.EvalSymlinks(bin); err == nil {
		bin = r
	}
	if strings.Contains(bin, string(filepath.Separator)+"go-build") {
		return fmt.Errorf("run setup from an installed binary, not go run")
	}
	if *serviceOnly {
		if _, err := install.Service(bin, false); err != nil {
			return err
		}
		return nil
	}
	w := &wizard{in: bufio.NewReader(os.Stdin), out: os.Stdout, interactive: isTTY(os.Stdin) && !*yes, yes: *yes}
	if err := app.EnsureHome(); err != nil {
		return err
	}
	firstRun := !exists(app.SettingsPath())
	s := app.LoadSettings()

	w.title("klaigo")
	w.say("A private night loop for people who work with AI agents. Everything stays on")
	w.say("this computer: klaigo reads times, folders and counts, never your prompts or code.")

	// 1. Agents
	w.step(1, "Looking for your agents")
	hs := install.Detect()
	found := false
	for _, h := range hs {
		if h.Found {
			found = true
			w.say("  %s %-12s %s", okMark, h.Label, tilde(h.Dir))
		} else {
			w.say("  %s %-12s not found", noMark, h.Label)
		}
	}
	if !found {
		w.say("")
		w.say("  No Claude Code, Codex or Hermes data was found. klaigo still serves its")
		w.say("  dashboard, and fills it once you use one of them.")
	}

	// 2. History
	w.step(2, "Reading your history")
	st, err := store.Open(app.DBPath(), 10*time.Second)
	if err != nil {
		return err
	}
	defer st.Close()
	start := time.Now()
	w.say("  Reading times, folders and counts from every session your agents kept. The first time takes a few seconds.")
	if _, err := ingest.All(st); err != nil {
		w.say("  some sessions could not be read: %v", err)
	}
	now := app.Now()
	coverage(w, st, hs)
	n := load.ScanRepos(st, now)
	w.say("  Checked %d project folders for uncommitted and unpushed work (%s).", n, time.Since(start).Round(100*time.Millisecond))

	// 3. Bedtime
	w.step(3, "Your bedtime")
	if d, err := metrics.Build(st, s, now); err == nil {
		if c, k := typicalEnd(d.Nights); k >= 3 {
			w.say("  On %d evenings with prompts in the last 4 weeks, your last prompt was typically around %s.", k, c)
		}
	}
	w.say("  klaigo has no universal rule: pick the time you want to be done by.")
	s.BedtimeWeekday = w.clock("Bedtime on Sunday to Thursday nights", pick(*weekday, s.BedtimeWeekday))
	s.BedtimeWeekend = w.clock("Bedtime on Friday and Saturday nights", pick(*weekend, s.BedtimeWeekend))

	if owner := daemon.PortOwner(s.Port); owner == "other" {
		for p := s.Port + 1; p < s.Port+50; p++ {
			if daemon.PortOwner(p) == "free" {
				w.say("  Port %d is used by another program; the dashboard will use %d.", s.Port, p)
				s.Port = p
				break
			}
		}
	}
	if err := app.SaveSettings(s); err != nil {
		return err
	}

	// 4. What the history says
	w.step(4, "What your history says")
	d, err := metrics.Build(st, s, now)
	if err != nil {
		return err
	}
	Summary(w.out, d, s)

	// 5. Connect agents
	w.step(5, "Connect your agents")
	var chosen []string
	codexTrust := false
	if *noHooks {
		w.say("  Skipped (--no-hooks). Connect later with: klaigo setup")
	} else {
		want := map[string]bool{}
		if *harness != "" {
			for _, h := range strings.Split(*harness, ",") {
				want[strings.TrimSpace(h)] = true
			}
		}
		w.say("  klaigo adds three hooks to each agent: session start, prompt and stop. They")
		w.say("  run in milliseconds, never block the agent, and speak at most once a night:")
		w.say("  the wind-down offer, and one line telling the agent it is the last task.")
		for _, h := range hs {
			if !h.Found || (*harness != "" && !want[h.Name]) {
				continue
			}
			what := fmt.Sprintf("edits %s, keeping a backup", tilde(install.HookTarget(h.Name)))
			if h.Name == "hermes" {
				what = fmt.Sprintf("adds a plugin in %s and enables it", tilde(install.HookTarget(h.Name)))
			}
			if w.confirm(fmt.Sprintf("Connect %s? (%s)", h.Label, what), true) {
				chosen = append(chosen, h.Name)
				if h.Name == "codex" {
					codexTrust = *pretrust || w.confirm(fmt.Sprintf("Codex runs new hooks only after you review them. Mark klaigo's hooks as trusted now? (edits %s)", tilde(install.CodexConfig())), !w.yes)
				}
			}
		}
		if len(chosen) > 0 {
			args := []string{"--harness", strings.Join(chosen, ","), "--no-service"}
			if codexTrust {
				args = append(args, "--codex-pretrust")
			}
			fmt.Fprintln(w.out)
			if err := install.Run(args, false); err != nil {
				w.say("  %v", err)
			}
		} else {
			w.say("  No agent connected. klaigo still reads their history for the dashboard.")
		}
	}

	// 6. Daemon and dashboard
	w.step(6, "Starting the dashboard")
	managed := false
	if !*noService {
		if managed, err = install.Service(bin, false); err != nil {
			w.say("  %v", err)
		}
	}
	if !managed || !daemon.Running(s) {
		if err := daemon.Ensure(bin); err != nil {
			w.say("  %v", err)
		} else if !managed {
			w.say("  Running in the background. After a reboot, `klaigo open` starts it again.")
		}
	}
	u := app.URL(s, "")
	w.say("")
	w.say("  Dashboard: %s", u)
	w.say("  Open it any time with: klaigo open")
	_ = st.Event(now, "setup", "", "", map[string]any{"first_run": firstRun, "harnesses": chosen, "load": d.Load})
	if !*noOpen && canOpenBrowser() {
		_ = daemon.OpenURL(u)
	}
	n0 := night.Upcoming(now, s, app.EffectiveLead(s))
	w.say("")
	w.say("Tonight your agents offer a five-minute brain dump from %s, before your %s bedtime.",
		n0.WindDown.Format("15:04"), n0.Bedtime.Format("15:04"))
	w.say("Remove everything with: klaigo uninstall --purge")
	return nil
}

// Summary prints the dashboard's headline numbers for a terminal.
func Summary(out io.Writer, d *metrics.Dashboard, s app.Settings) {
	p := func(f string, a ...any) { fmt.Fprintf(out, f+"\n", a...) }
	mark := map[metrics.Level]string{metrics.OK: "ok  ", metrics.Stretched: "!   ", metrics.High: "!!  ", metrics.Unknown: "·   "}
	p("  Overall: %s", d.Headline)
	p("")
	for _, ind := range d.Indicators {
		v := ind.Value
		if ind.Unit != "" && v != "–" {
			v += " " + ind.Unit
		}
		name := ind.Level.Name()
		if ind.Level == metrics.Unknown {
			name = "not enough data yet"
		}
		p("  %s%-26s %-28s %s", mark[ind.Level], ind.Title, v, name)
	}
	if len(d.Projects) > 0 {
		p("")
		p("  Projects weighing most (a project counts up to 1, less as it goes idle):")
		top := d.Projects
		if len(top) > 5 {
			top = top[:5]
		}
		for _, e := range top {
			p("    %-30s %.2f   last typed %s", trunc(e.Label, 30), e.Weight, ago(d.Now, e.LastHuman))
		}
	}
	if len(d.Drivers) > 0 {
		p("")
		p("  Where to start:")
		for _, ind := range d.Drivers {
			if ind.Action != "" {
				p("    - %s", ind.Action)
			}
		}
	}
	if d.Tonight.Forecast != "" {
		p("")
		p("  %s", d.Tonight.Forecast)
	}
}

func coverage(w *wizard, st *store.Store, hs []install.Harness) {
	label := map[string]string{}
	for _, h := range hs {
		label[h.Name] = h.Label
	}
	rows, err := st.DB.Query(`SELECT harness, COUNT(*), COUNT(DISTINCT session_id), MIN(ts) FROM messages WHERE kind = 'human' GROUP BY harness`)
	if err != nil {
		return
	}
	defer rows.Close()
	type cov struct {
		name          string
		prompts, sess int
		since         int64
	}
	var cs []cov
	for rows.Next() {
		var c cov
		if rows.Scan(&c.name, &c.prompts, &c.sess, &c.since) == nil {
			cs = append(cs, c)
		}
	}
	sort.Slice(cs, func(i, j int) bool { return cs[i].prompts > cs[j].prompts })
	if len(cs) == 0 {
		w.say("  No prompts found yet.")
		return
	}
	oldest := time.Now()
	for _, c := range cs {
		t := time.Unix(c.since, 0)
		if t.Before(oldest) {
			oldest = t
		}
		w.say("  %-12s %7s prompts you typed in %s sessions, since %s", label[c.name], thousands(c.prompts), thousands(c.sess), t.Format("2 Jan 2006"))
	}
	if days := int(time.Since(oldest).Hours() / 24); days < 28 {
		w.say("  That is %d days of history; the trends fill in over the coming weeks.", days)
	}
}

// typicalEnd is the median time of the last typed prompt over evenings
// with prompts, and how many evenings it is drawn from.
func typicalEnd(ns []metrics.NightPoint) (string, int) {
	var mins []float64
	for _, n := range ns {
		if n.Prompts == 0 || n.Last.IsZero() {
			continue
		}
		mins = append(mins, n.Last.Sub(n.Night.Evening).Minutes())
	}
	if len(mins) == 0 {
		return "", 0
	}
	sort.Float64s(mins)
	m := mins[len(mins)/2]
	if len(mins)%2 == 0 {
		m = (mins[len(mins)/2-1] + mins[len(mins)/2]) / 2
	}
	t := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(m/5) * 5 * time.Minute)
	return t.Format("15:04"), len(mins)
}

// ---- prompts

const (
	okMark = "✓"
	noMark = "–"
)

func (w *wizard) title(t string) { fmt.Fprintf(w.out, "\n%s\n\n", t) }
func (w *wizard) step(n int, t string) {
	fmt.Fprintf(w.out, "\n%d. %s\n", n, t)
}
func (w *wizard) say(f string, a ...any) { fmt.Fprintf(w.out, f+"\n", a...) }

func (w *wizard) ask(q, def string) string {
	if !w.interactive {
		w.say("  %s: %s", q, def)
		return def
	}
	fmt.Fprintf(w.out, "  %s [%s]: ", q, def)
	line, err := w.in.ReadString('\n')
	line = strings.TrimSpace(line)
	if err != nil && line == "" {
		w.interactive = false
		fmt.Fprintln(w.out)
		return def
	}
	if line == "" {
		return def
	}
	return line
}

func (w *wizard) clock(q, def string) string {
	for {
		v := w.ask(q+" (HH:MM)", def)
		if len(v) == 4 && v[1] == ':' {
			v = "0" + v
		}
		if night.ValidClock(v) {
			return v
		}
		w.say("  Please use a 24-hour time such as 23:30.")
	}
}

func (w *wizard) confirm(q string, def bool) bool {
	d := "Y/n"
	if !def {
		d = "y/N"
	}
	if !w.interactive {
		// Without a terminal, only --yes counts as consent.
		ans := def && w.yes
		v := "no"
		if ans {
			v = "yes"
		}
		w.say("  %s %s", q, v)
		return ans
	}
	for {
		fmt.Fprintf(w.out, "  %s [%s] ", q, d)
		line, err := w.in.ReadString('\n')
		line = strings.ToLower(strings.TrimSpace(line))
		switch {
		case line == "" && err != nil:
			w.interactive = false
			fmt.Fprintln(w.out)
			return false
		case line == "":
			return def
		case line == "y" || line == "yes":
			return true
		case line == "n" || line == "no":
			return false
		}
	}
}

// ---- helpers

func isTTY(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func canOpenBrowser() bool {
	if os.Getenv("SSH_CONNECTION") != "" {
		return false
	}
	if exists("/run/.containerenv") && !exists("/run/.toolboxenv") {
		return false
	}
	return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" || runtime.GOOS != "linux"
}

func thousands(n int) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func pick(flagVal, def string) string {
	if flagVal != "" {
		return flagVal
	}
	return def
}

func tilde(p string) string {
	if h, err := os.UserHomeDir(); err == nil && strings.HasPrefix(p, h+string(filepath.Separator)) {
		return "~" + p[len(h):]
	}
	return p
}

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func ago(now, t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	d := now.Sub(t)
	switch {
	case d < time.Hour:
		return "just now"
	case d < 24*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%d days ago", int(d.Hours()/24))
	}
}
