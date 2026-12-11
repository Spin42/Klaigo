// Package hook implements `klaigo hook`, the thin command each harness runs
// at session start, prompt submit and turn end.
//
// A hook never blocks or slows the harness: it works without the daemon,
// gives up after a short deadline, and always exits 0. Its only outputs are
// at most one context line for the model and one notice for the person.
package hook

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/klaigo/klaigo/internal/app"
	"github.com/klaigo/klaigo/internal/night"
	"github.com/klaigo/klaigo/internal/store"
)

const (
	Deadline  = 1500 * time.Millisecond
	busyLimit = 300 * time.Millisecond
	maxInput  = 8 << 20
)

// Events understood by klaigo, independent of the harness's names.
const (
	SessionStart = "session-start"
	Prompt       = "prompt"
	Stop         = "stop"
)

// Input is the harness payload reduced to what klaigo needs.
type Input struct {
	Harness, Event, Session, Cwd string
	StopHookActive               bool
}

// Output is what the hook decided to say.
type Output struct {
	Context string // one line for the model
	Notice  string // one line for the person
}

func parseInput(harness, event string, raw []byte) Input {
	var p struct {
		SessionID      string `json:"session_id"`
		Cwd            string `json:"cwd"`
		StopHookActive bool   `json:"stop_hook_active"`
	}
	_ = json.Unmarshal(raw, &p)
	in := Input{Harness: harness, Event: event, Session: p.SessionID, Cwd: p.Cwd, StopHookActive: p.StopHookActive}
	if in.Cwd == "" && harness != "hermes" {
		in.Cwd, _ = os.Getwd()
	}
	return in
}

// Run is the whole hook: read stdin, decide within the deadline, print the
// harness-specific answer. Errors are swallowed by design.
func Run(harness, event string, stdin io.Reader, stdout io.Writer) {
	raw, _ := io.ReadAll(io.LimitReader(stdin, maxInput))
	in := parseInput(harness, event, raw)

	done := make(chan Output, 1)
	go func() {
		defer func() {
			if recover() != nil {
				done <- Output{}
			}
		}()
		done <- Decide(in, app.Now())
	}()
	var out Output
	select {
	case out = <-done:
	case <-time.After(Deadline):
	}
	if s := Format(in, out); s != "" {
		fmt.Fprintln(stdout, s)
	}
}

// Decide records the event and returns what to say, if anything.
func Decide(in Input, now time.Time) Output {
	st, err := store.Open(app.DBPath(), busyLimit)
	if err != nil {
		spool(in, now)
		return Output{}
	}
	defer st.Close()
	dir := ""
	if in.Cwd != "" {
		dir = store.GitRoot(in.Cwd)
	}
	if err := st.TouchSession(in.Harness, in.Session, dir, now); err != nil {
		spool(in, now)
		return Output{}
	}
	_ = st.Event(now, "hook_"+in.Event, in.Harness, in.Session, nil)

	s := app.LoadSettings()
	var out Output
	switch in.Event {
	case SessionStart:
		out.Notice = morning(st, s, in, now)
	case Prompt:
		out = windDown(st, s, in, now, true)
	case Stop:
		if !in.StopHookActive {
			out = windDown(st, s, in, now, false)
		}
	}
	return out
}

func windDown(st *store.Store, s app.Settings, in Input, now time.Time, atPrompt bool) Output {
	var out Output
	if !s.WindDown {
		return out
	}
	n := night.Of(now, s, app.EffectiveLead(s))
	if !n.InWindDown(now) || st.NightClosed(n.Key) {
		return out
	}
	who := in.Harness + ":" + in.Session
	if atPrompt && s.Steering {
		if ok, _ := st.Claim("steer:"+n.Key, who, now); ok {
			out.Context = SteeringLine(n, now)
			_ = st.Event(now, "steering_sent", in.Harness, in.Session, map[string]any{"night": n.Key})
		}
	}
	if ok, _ := st.Claim("offer-terminal:"+n.Key, who, now); ok {
		out.Notice = fmt.Sprintf("klaigo: wind-down, bedtime %s. Brain dump, about 5 minutes: %s  (not tonight: klaigo skip)",
			n.Bedtime.Format("15:04"), app.URL(s, "dump"))
		_ = st.Event(now, "dump_offered", in.Harness, in.Session, map[string]any{"night": n.Key, "via": "terminal"})
	}
	return out
}

// SteeringLine is phrased as facts, not orders: imperative injected text
// can trip the model's injection defenses.
func SteeringLine(n night.Night, now time.Time) string {
	return fmt.Sprintf("Local time is %s. The user declared %s as bedtime tonight, so this is their last task of the night. "+
		"A good outcome is reaching a clean stopping point and ending with a short note of what is still open.",
		now.Format("15:04"), n.Bedtime.Format("15:04"))
}

func morning(st *store.Store, s app.Settings, in Input, now time.Time) string {
	key := night.MorningKey(now, s)
	if key == "" {
		return ""
	}
	first, decisions, err := st.OpenItems(now)
	if err != nil || (first == nil && len(decisions) == 0) {
		return ""
	}
	if ok, _ := st.Claim("morning:"+key, in.Harness+":"+in.Session, now); !ok {
		return ""
	}
	_ = st.Event(now, "morning_shown", in.Harness, in.Session, map[string]any{"via": "terminal"})
	return MorningText(first, decisions)
}

// MorningText is the one-line morning view.
func MorningText(first *store.Item, decisions []store.Item) string {
	var b strings.Builder
	b.WriteString("klaigo, this morning:")
	if first != nil {
		b.WriteString(" first step: " + label(*first))
		b.WriteString(".")
	}
	if len(decisions) > 0 {
		b.WriteString(" Open decisions: ")
		for i, d := range decisions {
			if i > 0 {
				b.WriteString("; ")
			}
			b.WriteString(label(d))
		}
		b.WriteString(".")
	}
	return b.String()
}

func label(it store.Item) string {
	if it.Project != "" {
		return it.Text + " [" + it.Project + "]"
	}
	return it.Text
}

// spool keeps an event when the store is busy or broken; the daemon reads
// the spool later. Each line is one small O_APPEND write.
func spool(in Input, now time.Time) {
	if app.EnsureHome() != nil {
		return
	}
	f, err := os.OpenFile(app.SpoolPath(), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	b, _ := json.Marshal(map[string]any{
		"ts": now.Unix(), "harness": in.Harness, "event": in.Event, "session": in.Session, "cwd": in.Cwd,
	})
	_, _ = f.Write(append(b, '\n'))
}

// Format renders the output in the harness's hook protocol.
func Format(in Input, out Output) string {
	if out.Context == "" && out.Notice == "" {
		return ""
	}
	switch in.Harness {
	case "hermes":
		// The klaigo Hermes plugin passes context to the model and shows
		// the notice through ctx.post_message.
		b, _ := json.Marshal(map[string]string{"context": out.Context, "notice": out.Notice})
		return string(b)
	default:
		// Claude Code and Codex share this protocol.
		m := map[string]any{}
		if out.Notice != "" {
			m["systemMessage"] = out.Notice
		}
		if out.Context != "" && in.Event != Stop {
			name := map[string]string{SessionStart: "SessionStart", Prompt: "UserPromptSubmit"}[in.Event]
			m["hookSpecificOutput"] = map[string]string{"hookEventName": name, "additionalContext": out.Context}
		}
		if len(m) == 0 {
			return ""
		}
		b, _ := json.Marshal(m)
		return string(b)
	}
}
