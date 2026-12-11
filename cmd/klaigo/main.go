// Command klaigo is a private, local night loop for people who work with
// AI coding agents: a wind-down offer, a brain dump, a project ledger and a
// short morning view.
package main

import (
	"flag"
	"fmt"
	"os"
	"sort"
	"time"

	"github.com/klaigo/klaigo/internal/app"
	"github.com/klaigo/klaigo/internal/daemon"
	"github.com/klaigo/klaigo/internal/hook"
	"github.com/klaigo/klaigo/internal/ingest"
	"github.com/klaigo/klaigo/internal/install"
	"github.com/klaigo/klaigo/internal/load"
	"github.com/klaigo/klaigo/internal/night"
	"github.com/klaigo/klaigo/internal/report"
	"github.com/klaigo/klaigo/internal/store"
)

const usage = `klaigo: a private night loop for agent-heavy developers

Usage:
  klaigo install [--harness all|claude,codex,hermes] [--no-service] [--codex-pretrust]
  klaigo uninstall [--harness ...] [--purge]
  klaigo init              read all past sessions, check repositories, list what you carry
  klaigo daemon            run the local daemon (started at login by install)
  klaigo open [page]       open the local UI (home), or: dump, morning, projects, history, settings
  klaigo skip              not tonight: skip tonight's dump
  klaigo status            show tonight's times and what klaigo has seen
  klaigo ingest            read new session data from all harnesses once
  klaigo report [--days N] projects of the last 14 days and late-night histogram
  klaigo hook --harness H EVENT   called by the harness; EVENT is session-start, prompt or stop

Data lives in ` + "$KLAIGO_HOME" + ` (default ~/.local/share/klaigo) and never leaves this machine.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Print(usage)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	switch cmd {
	case "hook":
		runHook(args)
	case "ingest":
		runIngest()
	case "init":
		runInit()
	case "report":
		fs := flag.NewFlagSet("report", flag.ExitOnError)
		days := fs.Int("days", 28, "nights to show")
		_ = fs.Parse(args)
		st := mustStore()
		defer st.Close()
		_, _ = ingest.All(st)
		report.Text(os.Stdout, st, app.LoadSettings(), app.Now(), *days)
	case "daemon":
		if err := daemon.Run(); err != nil {
			fatal(err)
		}
	case "open":
		page := ""
		if len(args) > 0 && args[0] != "home" {
			page = args[0]
		}
		u := app.URL(app.LoadSettings(), page)
		fmt.Println(u)
		_ = daemon.OpenURL(u)
	case "skip":
		runSkip()
	case "status":
		runStatus()
	case "install":
		if err := install.Run(args, false); err != nil {
			fatal(err)
		}
		fmt.Println()
		runInit()
	case "uninstall":
		if err := install.Run(args, true); err != nil {
			fatal(err)
		}
	case "-h", "--help", "help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "klaigo: unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}
}

func runHook(args []string) {
	// Always exit 0: a failed hook must never block the harness.
	fs := flag.NewFlagSet("hook", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	harness := fs.String("harness", "claude", "")
	if fs.Parse(args) != nil || fs.NArg() != 1 {
		os.Exit(0)
	}
	hook.Run(*harness, fs.Arg(0), os.Stdin, os.Stdout)
	os.Exit(0)
}

func runIngest() {
	st := mustStore()
	defer st.Close()
	start := time.Now()
	stats, err := ingest.All(st)
	names := make([]string, 0, len(stats))
	for k := range stats {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		s := stats[k]
		fmt.Printf("%-7s %4d files changed  %6d human prompts  %6d agent messages  %5d turns\n", k, s.Files, s.Human, s.Agent, s.Turns)
	}
	fmt.Printf("took %s\n", time.Since(start).Round(time.Millisecond))
	if err != nil {
		fatal(err)
	}
}

// runInit is the first-run scan: every session the harnesses still keep,
// the repository state of each project, and the resulting load.
func runInit() {
	st := mustStore()
	defer st.Close()
	now := app.Now()
	s := app.LoadSettings()
	fmt.Println("Reading past sessions from Claude Code, Codex and Hermes (metadata only)...")
	if _, err := ingest.All(st); err != nil {
		fmt.Fprintln(os.Stderr, "klaigo: ingest:", err)
	}
	n := load.ScanRepos(st, now)
	fmt.Printf("Checked the repositories of %d projects (counts only).\n\n", n)
	entries, total, err := load.Compute(st, s.LoadHalfLife, now)
	if err != nil {
		fatal(err)
	}
	load.Text(os.Stdout, entries, total, s)
	_ = st.Event(now, "init", "", "", map[string]any{"projects": len(entries), "load": total})
	fmt.Printf("\nDecide on each in the ledger: %s\n", app.URL(s, "projects"))
}

func runSkip() {
	st := mustStore()
	defer st.Close()
	now := app.Now()
	s := app.LoadSettings()
	n := night.Of(now, s, app.EffectiveLead(s))
	if err := daemon.SkipNight(st, n.Key, now, "cli"); err != nil {
		fatal(err)
	}
	fmt.Println("Not tonight. Recorded as skipped.")
}

func runStatus() {
	st := mustStore()
	defer st.Close()
	now := app.Now()
	s := app.LoadSettings()
	lead := app.EffectiveLead(s)
	n := night.Upcoming(now, s, lead)
	fmt.Printf("Night of %s: wind-down %s, bedtime %s (lead %d min), ends %s\n", n.Key,
		n.WindDown.Format("Mon 15:04"), n.Bedtime.Format("Mon 15:04"), lead, n.End.Format("Mon 15:04"))
	switch {
	case st.NightClosed(n.Key):
		fmt.Println("Tonight: closed (dump done or skipped).")
	case n.InWindDown(now):
		fmt.Println("Tonight: in wind-down.")
	default:
		fmt.Println("Tonight: not in wind-down yet.")
	}
	_, total, _ := load.Compute(st, s.LoadHalfLife, now)
	fmt.Printf("Carrying about %.1f projects' worth; %d active projects in the last 14 days; limit %d\n",
		total, st.ActiveCount(now.AddDate(0, 0, -14)), s.ActiveLimit)
	var sessions, human int
	_ = st.DB.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&sessions)
	_ = st.DB.QueryRow(`SELECT COUNT(*) FROM messages WHERE kind = 'human'`).Scan(&human)
	fmt.Printf("Seen: %d sessions, %d human prompts. UI: %s\n", sessions, human, app.URL(s, ""))
	fmt.Printf("Daemon: %s\n", daemon.Probe(s))
}

func mustStore() *store.Store {
	st, err := store.Open(app.DBPath(), 5*time.Second)
	if err != nil {
		fatal(err)
	}
	return st
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "klaigo:", err)
	os.Exit(1)
}
