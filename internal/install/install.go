// Package install adds klaigo's hooks to each harness and registers the
// daemon to start at login. Uninstall removes exactly what install added.
package install

import (
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/klaigo/klaigo/internal/app"
	"github.com/klaigo/klaigo/internal/ingest"
)

type opts struct {
	harnesses []string
	service   bool
	pretrust  bool
	purge     bool
	bin       string
}

func Run(args []string, uninstall bool) error {
	name := "install"
	if uninstall {
		name = "uninstall"
	}
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	harness := fs.String("harness", "all", "comma-separated: claude, codex, hermes, or all")
	noService := fs.Bool("no-service", false, "do not register the daemon to start at login")
	pretrust := fs.Bool("codex-pretrust", false, "mark klaigo's Codex hooks as trusted (otherwise review them with /hooks in Codex)")
	purge := fs.Bool("purge", false, "uninstall only: also delete all klaigo data")
	serviceOnly := fs.Bool("service-only", false, "only register (or remove) the login service; run this on the host when the harnesses run in a container")
	_ = fs.Parse(args)

	bin, err := os.Executable()
	if err != nil {
		return err
	}
	if r, err := filepath.EvalSymlinks(bin); err == nil {
		bin = r
	}
	o := opts{service: !*noService, pretrust: *pretrust, purge: *purge, bin: bin}
	if *serviceOnly {
		o.service = true
		o.harnesses = nil
	} else if *harness == "all" {
		o.harnesses = []string{"claude", "codex", "hermes"}
	} else {
		o.harnesses = strings.Split(*harness, ",")
	}
	if !uninstall && strings.Contains(bin, string(filepath.Separator)+"go-build") {
		return errors.New("run install from an installed binary (go build -o ~/.local/bin/klaigo ./cmd/klaigo), not go run")
	}

	var errs []error
	for _, h := range o.harnesses {
		var err error
		switch strings.TrimSpace(h) {
		case "claude":
			err = claude(o, uninstall)
		case "codex":
			err = codex(o, uninstall)
		case "hermes":
			err = hermes(o, uninstall)
		default:
			err = fmt.Errorf("unknown harness %q", h)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", h, err))
		}
	}
	if o.service {
		if _, err := Service(o.bin, uninstall); err != nil {
			errs = append(errs, fmt.Errorf("service: %w", err))
		}
	}
	if uninstall && o.purge {
		if err := os.RemoveAll(app.Home()); err != nil {
			errs = append(errs, err)
		} else {
			fmt.Println("data: removed", app.Home())
		}
	}
	return errors.Join(errs...)
}

// Harness is an agent klaigo can read and hook into.
type Harness struct {
	Name, Label, Dir string
	Found            bool
}

// Detect lists the supported agents and whether each has a data directory here.
func Detect() []Harness {
	hs := []Harness{
		{Name: "claude", Label: "Claude Code", Dir: ingest.ClaudeDir()},
		{Name: "codex", Label: "Codex", Dir: ingest.CodexDir()},
		{Name: "hermes", Label: "Hermes", Dir: ingest.HermesDir()},
	}
	for i := range hs {
		if fi, err := os.Stat(hs[i].Dir); err == nil && fi.IsDir() {
			hs[i].Found = true
		}
	}
	return hs
}

// HookTarget is the file install edits for a harness.
func HookTarget(name string) string {
	switch name {
	case "claude":
		return filepath.Join(ingest.ClaudeDir(), "settings.json")
	case "codex":
		h, _ := codexPaths(ingest.CodexDir())
		return h
	case "hermes":
		return filepath.Join(ingest.HermesDir(), "plugins", "klaigo")
	}
	return ""
}

// CodexConfig is the file that records which Codex hooks are trusted.
func CodexConfig() string {
	_, c := codexPaths(ingest.CodexDir())
	return c
}

func shellQuote(s string) string {
	if !strings.ContainsAny(s, " \t'\"$`\\&;|<>()*?[]#~") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func cmdFor(o opts, harness, event string) string {
	return shellQuote(o.bin) + " hook --harness " + harness + " " + event
}

// ---- Claude Code

func claude(o opts, uninstall bool) error {
	dir := ingest.ClaudeDir()
	if _, err := os.Stat(dir); err != nil {
		if uninstall {
			return nil
		}
		return fmt.Errorf("%s not found; is Claude Code installed?", dir)
	}
	path := filepath.Join(dir, "settings.json")
	specs := []hookSpec{
		{"SessionStart", cmdFor(o, "claude", "session-start")},
		{"UserPromptSubmit", cmdFor(o, "claude", "prompt")},
		{"Stop", cmdFor(o, "claude", "stop")},
	}
	changed, err := editHooksFile(path, "claude", specs, uninstall)
	if err != nil {
		return err
	}
	report("claude", path, changed, uninstall)
	return nil
}

// ---- Codex

func codex(o opts, uninstall bool) error {
	dir := ingest.CodexDir()
	if _, err := os.Stat(dir); err != nil {
		if uninstall {
			return nil
		}
		return fmt.Errorf("%s not found; is Codex installed?", dir)
	}
	if os.Getenv("CODEX_HOME") != "" {
		if a, err := filepath.Abs(dir); err == nil {
			dir = a
		}
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			dir = r
		}
	}
	hooksPath, configPath := codexPaths(dir)
	if uninstall {
		if entries, err := codexTrustEntries(hooksPath); err == nil && len(entries) > 0 {
			if err := editCodexTrust(configPath, hooksPath, entries, true); err != nil {
				return err
			}
		}
	}
	specs := []hookSpec{
		{"SessionStart", cmdFor(o, "codex", "session-start")},
		{"UserPromptSubmit", cmdFor(o, "codex", "prompt")},
		{"Stop", cmdFor(o, "codex", "stop")},
	}
	changed, err := editHooksFile(hooksPath, "codex", specs, uninstall)
	if err != nil {
		return err
	}
	report("codex", hooksPath, changed, uninstall)
	if uninstall {
		return nil
	}
	if o.pretrust {
		entries, err := codexTrustEntries(hooksPath)
		if err != nil {
			return err
		}
		if err := editCodexTrust(configPath, hooksPath, entries, false); err != nil {
			return err
		}
		fmt.Printf("codex:  marked %d klaigo hooks as trusted in %s\n", len(entries), configPath)
	} else {
		fmt.Println("codex:  Codex runs new hooks only after review. Start codex, type /hooks and trust the three klaigo hooks,")
		fmt.Println("        or rerun: klaigo install --harness codex --codex-pretrust")
	}
	return nil
}

// ---- Hermes

func hermes(o opts, uninstall bool) error {
	dir := ingest.HermesDir()
	if _, err := os.Stat(dir); err != nil {
		if uninstall {
			return nil
		}
		return fmt.Errorf("%s not found; is Hermes Agent installed?", dir)
	}
	pdir := filepath.Join(dir, "plugins", "klaigo")
	hermesBin, _ := exec.LookPath("hermes")
	if uninstall {
		if hermesBin != "" {
			_ = exec.Command(hermesBin, "plugins", "disable", "klaigo").Run()
		}
		if err := os.RemoveAll(pdir); err != nil {
			return err
		}
		fmt.Println("hermes: removed", pdir)
		return nil
	}
	if err := os.MkdirAll(pdir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(pdir, "plugin.yaml"), []byte(hermesManifest), 0o644); err != nil {
		return err
	}
	code := strings.Replace(hermesPlugin, "@@KLAIGO@@", pyString(o.bin), 1)
	if err := os.WriteFile(filepath.Join(pdir, "__init__.py"), []byte(code), 0o644); err != nil {
		return err
	}
	fmt.Println("hermes: wrote plugin", pdir)
	if hermesBin == "" {
		fmt.Println("hermes: `hermes` is not on PATH; enable the plugin with: hermes plugins enable klaigo")
		return nil
	}
	out, err := exec.Command(hermesBin, "plugins", "enable", "klaigo").CombinedOutput()
	if err != nil {
		return fmt.Errorf("hermes plugins enable klaigo: %v: %s", err, strings.TrimSpace(string(out)))
	}
	fmt.Println("hermes: enabled plugin klaigo")
	return nil
}

func pyString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// ---- login service

// Service registers the daemon to start at login, or removes it. managed is
// false when this system has no login service klaigo can use; the caller
// then starts the daemon itself.
func Service(bin string, uninstall bool) (managed bool, err error) {
	o := opts{bin: bin}
	home, _ := os.UserHomeDir()
	if _, err := os.Stat("/run/.toolboxenv"); err == nil {
		verb := "install"
		if uninstall {
			verb = "uninstall"
		}
		fmt.Println("daemon: this is a toolbox container, where the login service cannot be registered.")
		fmt.Printf("        In a terminal on the host, run: %s %s --service-only\n", o.bin, verb)
		return false, nil
	}
	switch runtime.GOOS {
	case "linux":
		if _, err := os.Stat("/run/systemd/system"); err != nil {
			if !uninstall {
				fmt.Println("daemon: no systemd on this system; klaigo starts the daemon when you run klaigo open")
			}
			return false, nil
		}
		unitDir := filepath.Join(home, ".config", "systemd", "user")
		unit := filepath.Join(unitDir, "klaigo.service")
		if uninstall {
			_ = exec.Command("systemctl", "--user", "disable", "--now", "klaigo.service").Run()
			_ = os.Remove(unit)
			_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
			fmt.Println("daemon: removed", unit)
			return false, nil
		}
		if err := os.MkdirAll(unitDir, 0o755); err != nil {
			return false, err
		}
		env := ""
		for _, k := range passEnv {
			if v := os.Getenv(k); v != "" {
				env += "Environment=" + strconv.Quote(k+"="+v) + "\n"
			}
		}
		body := fmt.Sprintf(systemdUnit, env, o.bin)
		if err := os.WriteFile(unit, []byte(body), 0o644); err != nil {
			return false, err
		}
		_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
		if out, err := exec.Command("systemctl", "--user", "enable", "--now", "klaigo.service").CombinedOutput(); err != nil {
			return false, fmt.Errorf("systemctl --user enable --now klaigo: %v: %s", err, strings.TrimSpace(string(out)))
		}
		_ = exec.Command("systemctl", "--user", "restart", "klaigo.service").Run()
		fmt.Println("daemon: started, and starts at login (systemd user unit", unit+")")
		return true, nil
	case "darwin":
		agentDir := filepath.Join(home, "Library", "LaunchAgents")
		plist := filepath.Join(agentDir, "dev.klaigo.daemon.plist")
		if uninstall {
			_ = exec.Command("launchctl", "unload", plist).Run()
			_ = os.Remove(plist)
			fmt.Println("daemon: removed", plist)
			return false, nil
		}
		if err := os.MkdirAll(agentDir, 0o755); err != nil {
			return false, err
		}
		env := ""
		for _, k := range passEnv {
			if v := os.Getenv(k); v != "" {
				env += "<key>" + k + "</key><string>" + xmlEscape(v) + "</string>"
			}
		}
		if env != "" {
			env = "<key>EnvironmentVariables</key><dict>" + env + "</dict>"
		}
		if err := os.WriteFile(plist, []byte(fmt.Sprintf(launchdPlist, xmlEscape(o.bin), env)), 0o644); err != nil {
			return false, err
		}
		_ = exec.Command("launchctl", "unload", plist).Run()
		if out, err := exec.Command("launchctl", "load", plist).CombinedOutput(); err != nil {
			return false, fmt.Errorf("launchctl load: %v: %s", err, strings.TrimSpace(string(out)))
		}
		fmt.Println("daemon: started, and starts at login (launchd agent", plist+")")
		return true, nil
	}
	return false, nil
}

// passEnv are the variables that locate klaigo's and the agents' data; the
// login service needs the same values as the shell that ran setup.
var passEnv = []string{"KLAIGO_HOME", "CLAUDE_CONFIG_DIR", "CODEX_HOME", "HERMES_HOME"}

func xmlEscape(v string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(v))
	return b.String()
}

func report(h, path string, changed, uninstall bool) {
	switch {
	case uninstall && changed:
		fmt.Printf("%-7s removed klaigo hooks from %s\n", h+":", path)
	case uninstall:
		fmt.Printf("%-7s no klaigo hooks in %s\n", h+":", path)
	case changed:
		fmt.Printf("%-7s added hooks (SessionStart, UserPromptSubmit, Stop) to %s\n", h+":", path)
	default:
		fmt.Printf("%-7s hooks already present in %s\n", h+":", path)
	}
}

const systemdUnit = `[Unit]
Description=klaigo night loop daemon

[Service]
%sExecStart=%s daemon
Restart=on-failure
RestartSec=10

[Install]
WantedBy=default.target
`

const launchdPlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>dev.klaigo.daemon</string>
  <key>ProgramArguments</key><array><string>%s</string><string>daemon</string></array>
  %s
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
</dict>
</plist>
`
