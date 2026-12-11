// Package daemon is klaigo's resident process: it ingests session data,
// derives the wind-down lead time, sends the desktop offer once per night,
// enforces dump retention and serves the local UI.
//
// Correctness never depends on it running: hooks decide from the store and
// the cached policy, and "once per night" is a row claimed in SQLite.
package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spin42/klaigo/internal/app"
	"github.com/spin42/klaigo/internal/ingest"
	"github.com/spin42/klaigo/internal/load"
	"github.com/spin42/klaigo/internal/night"
	"github.com/spin42/klaigo/internal/notify"
	"github.com/spin42/klaigo/internal/store"
	"github.com/spin42/klaigo/internal/web"
)

const (
	tickEvery     = time.Minute
	repoScanEvery = time.Hour
)

var lastRepoScan time.Time

func Run() error {
	if err := app.EnsureHome(); err != nil {
		return err
	}
	st, err := store.Open(app.DBPath(), 5*time.Second)
	if err != nil {
		return err
	}
	defer st.Close()
	s := app.LoadSettings()
	token, err := app.Token()
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(s.Port))
	if err != nil {
		return fmt.Errorf("listen on 127.0.0.1:%d (is another klaigo daemon running?): %w", s.Port, err)
	}
	srv := &http.Server{Handler: web.New(st, token, s.Port, SkipNight), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("ui server: %v", err)
		}
	}()
	log.Printf("klaigo daemon: UI on 127.0.0.1:%d, data in %s", s.Port, app.Home())
	_ = os.WriteFile(pidPath(), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600)
	defer os.Remove(pidPath())

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	t := time.NewTicker(tickEvery)
	defer t.Stop()
	for {
		Tick(st, app.Now())
		select {
		case <-ctx.Done():
			sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			return srv.Shutdown(sctx)
		case <-t.C:
		}
	}
}

// Tick is one pass of the daemon's periodic work.
func Tick(st *store.Store, now time.Time) {
	s := app.LoadSettings()
	if _, err := ingest.All(st); err != nil {
		log.Printf("ingest: %v", err)
	}
	drainSpool(st)
	_ = app.SavePolicy(app.Policy{LeadMinutes: st.LeadMinutes(now), ComputedAt: now})
	retention(st, s, now)
	if now.Sub(lastRepoScan) >= repoScanEvery {
		load.ScanRepos(st, now)
		lastRepoScan = now
	}

	n := night.Of(now, s, app.EffectiveLead(s))
	if s.WindDown && s.Desktop && n.InWindDown(now) && !st.NightClosed(n.Key) {
		if ok, _ := st.Claim("offer-desktop:"+n.Key, "daemon", now); ok {
			offer(st, s, n, now)
		}
	}
}

func offer(st *store.Store, s app.Settings, n night.Night, now time.Time) {
	u := app.URL(s, "dump")
	body := fmt.Sprintf("Bedtime %s. A five-minute brain dump closes the day.", n.Bedtime.Format("15:04"))
	err := notify.Send("klaigo: wind-down", body,
		[][2]string{{"default", "Open dump"}, {"open", "Open dump"}, {"skip", "Not tonight"}},
		func(key string) {
			switch key {
			case "skip":
				_ = SkipNight(st, n.Key, app.Now(), "notification")
			default:
				_ = OpenURL(u)
			}
		})
	_ = st.Event(now, "dump_offered", "", "", map[string]any{"night": n.Key, "via": "desktop", "ok": err == nil})
	if err != nil {
		log.Printf("notification: %v", err)
	}
}

// SkipNight records "not tonight" for a night. Nothing else is asked.
func SkipNight(st *store.Store, nightKey string, now time.Time, via string) error {
	r, err := st.DB.Exec(`UPDATE dumps SET skipped = 1 WHERE night = ? AND closed_at IS NULL`, nightKey)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		if _, err := st.DB.Exec(`INSERT INTO dumps(night, opened_at, skipped) VALUES (?, ?, 1)`, nightKey, now.Unix()); err != nil {
			return err
		}
	}
	return st.Event(now, "dump_skipped", "", "", map[string]any{"night": nightKey, "via": via})
}

func retention(st *store.Store, s app.Settings, now time.Time) {
	if s.DumpRetention <= 0 {
		return
	}
	cut := now.AddDate(0, 0, -s.DumpRetention).Unix()
	_, _ = st.DB.Exec(`DELETE FROM items WHERE dump_id IN (SELECT id FROM dumps WHERE opened_at < ?)`, cut)
	_, _ = st.DB.Exec(`DELETE FROM dumps WHERE opened_at < ?`, cut)
}

// drainSpool imports events that hooks wrote while the store was busy.
func drainSpool(st *store.Store) {
	p := app.SpoolPath()
	tmp := p + ".draining"
	if err := os.Rename(p, tmp); err != nil {
		return
	}
	f, err := os.Open(tmp)
	if err != nil {
		return
	}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e struct {
			TS      int64  `json:"ts"`
			Harness string `json:"harness"`
			Event   string `json:"event"`
			Session string `json:"session"`
			Cwd     string `json:"cwd"`
		}
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		t := time.Unix(e.TS, 0)
		dir := ""
		if e.Cwd != "" {
			dir = store.GitRoot(e.Cwd)
		}
		_ = st.TouchSession(e.Harness, e.Session, dir, t)
		_ = st.Event(t, "hook_"+e.Event, e.Harness, e.Session, map[string]any{"spooled": true})
	}
	f.Close()
	_ = os.Remove(tmp)
}

// Probe reports whether the daemon answers on its port.
// Running reports whether a klaigo daemon answers on the configured port.
func Running(s app.Settings) bool { return PortOwner(s.Port) == "klaigo" }

// PortOwner returns "klaigo" when a klaigo daemon answers on 127.0.0.1:port,
// "free" when nothing listens there, and "other" for any other program.
func PortOwner(port int) string {
	c := http.Client{Timeout: 400 * time.Millisecond}
	r, err := c.Get("http://127.0.0.1:" + strconv.Itoa(port) + "/healthz")
	if err != nil {
		if ln, lerr := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port)); lerr == nil {
			ln.Close()
			return "free"
		}
		return "other"
	}
	defer r.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(r.Body, 64))
	if string(body) == web.HealthBody() {
		return "klaigo"
	}
	return "other"
}

func Probe(s app.Settings) string {
	if Running(s) {
		return "running on 127.0.0.1:" + strconv.Itoa(s.Port)
	}
	return "not running"
}

func pidPath() string { return app.Home() + string(os.PathSeparator) + "daemon.pid" }

// Stop ends the daemon recorded in the PID file, if it still answers.
func Stop() {
	b, err := os.ReadFile(pidPath())
	if err != nil {
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || !Running(app.LoadSettings()) {
		return
	}
	if p, err := os.FindProcess(pid); err == nil {
		if p.Signal(os.Interrupt) != nil {
			_ = p.Kill()
		}
	}
}

// LogPath is where a daemon started in the background writes its log.
func LogPath() string { return app.Home() + string(os.PathSeparator) + "daemon.log" }

// Ensure starts the daemon in the background unless one already answers, and
// waits up to three seconds for it to serve.
func Ensure(bin string) error {
	s := app.LoadSettings()
	if Running(s) {
		return nil
	}
	if err := app.EnsureHome(); err != nil {
		return err
	}
	logf, err := os.OpenFile(LogPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer logf.Close()
	cmd := exec.Command(bin, "daemon")
	cmd.Stdout, cmd.Stderr = logf, logf
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	for i := 0; i < 30; i++ {
		time.Sleep(100 * time.Millisecond)
		if Running(s) {
			return nil
		}
	}
	return fmt.Errorf("the daemon did not start; see %s", LogPath())
}

func OpenURL(u string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", u)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	default:
		cmd = exec.Command("xdg-open", u)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
