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
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"github.com/klaigo/klaigo/internal/app"
	"github.com/klaigo/klaigo/internal/ingest"
	"github.com/klaigo/klaigo/internal/load"
	"github.com/klaigo/klaigo/internal/night"
	"github.com/klaigo/klaigo/internal/notify"
	"github.com/klaigo/klaigo/internal/store"
	"github.com/klaigo/klaigo/internal/web"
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
func Probe(s app.Settings) string {
	c := http.Client{Timeout: 300 * time.Millisecond}
	r, err := c.Get("http://127.0.0.1:" + strconv.Itoa(s.Port) + "/healthz")
	if err != nil {
		return "not running"
	}
	r.Body.Close()
	return "running on 127.0.0.1:" + strconv.Itoa(s.Port)
}

func OpenURL(u string) error {
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	cmd := exec.Command(name, u)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
