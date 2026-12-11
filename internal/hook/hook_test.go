package hook

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/klaigo/klaigo/internal/app"
	"github.com/klaigo/klaigo/internal/store"
)

func at(s string) time.Time {
	t, _ := time.ParseInLocation("2006-01-02 15:04", s, time.Local)
	return t
}

func setup(t *testing.T) {
	t.Setenv("KLAIGO_HOME", t.TempDir())
	_ = app.SaveSettings(app.DefaultSettings())
	_ = app.SavePolicy(app.Policy{LeadMinutes: 30})
}

func TestOncePerNightAcrossSessions(t *testing.T) {
	setup(t)
	night := at("2026-12-10 23:10") // inside wind-down (23:00 to 06:00)
	a := Decide(Input{Harness: "claude", Event: Prompt, Session: "a", Cwd: "/tmp"}, night)
	b := Decide(Input{Harness: "codex", Event: Prompt, Session: "b", Cwd: "/tmp"}, night.Add(time.Minute))
	if a.Context == "" || a.Notice == "" {
		t.Fatalf("first session should get the line and the offer: %+v", a)
	}
	if b.Context != "" || b.Notice != "" {
		t.Fatalf("second session must stay quiet: %+v", b)
	}
	if !strings.Contains(a.Notice, "/dump") || !strings.Contains(a.Context, "23:30") {
		t.Fatalf("unexpected texts: %+v", a)
	}
}

func TestQuietBeforeWindDownAndAfterDump(t *testing.T) {
	setup(t)
	if o := Decide(Input{Harness: "claude", Event: Prompt, Session: "a"}, at("2026-12-10 21:00")); o != (Output{}) {
		t.Fatalf("evening before wind-down: %+v", o)
	}
	st, _ := store.Open(app.DBPath(), time.Second)
	_, _ = st.DB.Exec(`INSERT INTO dumps(night, opened_at, closed_at) VALUES ('2026-12-10', 1, 2)`)
	st.Close()
	if o := Decide(Input{Harness: "claude", Event: Stop, Session: "a"}, at("2026-12-10 23:40")); o != (Output{}) {
		t.Fatalf("after the dump klaigo is quiet: %+v", o)
	}
}

func TestStopOffersWithoutContext(t *testing.T) {
	setup(t)
	o := Decide(Input{Harness: "claude", Event: Stop, Session: "a"}, at("2026-12-10 23:10"))
	if o.Context != "" || o.Notice == "" {
		t.Fatalf("stop: %+v", o)
	}
	if s := Format(Input{Harness: "claude", Event: Stop}, Output{Context: "x", Notice: "n"}); strings.Contains(s, "additionalContext") {
		t.Fatalf("stop must not carry context: %s", s)
	}
}

func TestMorningOnce(t *testing.T) {
	setup(t)
	st, _ := store.Open(app.DBPath(), time.Second)
	now := at("2026-12-11 08:30")
	_, _ = st.DB.Exec(`INSERT INTO dumps(id, night, opened_at, closed_at) VALUES (1, '2026-12-10', ?, ?)`, now.Add(-9*time.Hour).Unix(), now.Add(-9*time.Hour).Unix())
	_, _ = st.DB.Exec(`INSERT INTO items(dump_id, kind, text, created_at) VALUES (1, 'first_step', 'rerun the flaky test', ?), (1, 'decision', 'keep or drop the cache', ?)`,
		now.Add(-9*time.Hour).Unix(), now.Add(-9*time.Hour).Unix())
	st.Close()
	o := Decide(Input{Harness: "hermes", Event: SessionStart, Session: "h"}, now)
	if !strings.Contains(o.Notice, "rerun the flaky test") || !strings.Contains(o.Notice, "keep or drop") {
		t.Fatalf("morning: %+v", o)
	}
	if o2 := Decide(Input{Harness: "claude", Event: SessionStart, Session: "c"}, now.Add(time.Hour)); o2.Notice != "" {
		t.Fatalf("morning shown twice: %+v", o2)
	}
}

func TestFormats(t *testing.T) {
	out := Output{Context: "ctx", Notice: "note"}
	var c map[string]any
	_ = json.Unmarshal([]byte(Format(Input{Harness: "codex", Event: Prompt}, out)), &c)
	hso, _ := c["hookSpecificOutput"].(map[string]any)
	if c["systemMessage"] != "note" || hso["hookEventName"] != "UserPromptSubmit" || hso["additionalContext"] != "ctx" {
		t.Fatalf("codex/claude format: %v", c)
	}
	var h map[string]string
	_ = json.Unmarshal([]byte(Format(Input{Harness: "hermes", Event: Prompt}, out)), &h)
	if h["context"] != "ctx" || h["notice"] != "note" {
		t.Fatalf("hermes format: %v", h)
	}
	if Format(Input{Harness: "claude", Event: Prompt}, Output{}) != "" {
		t.Fatal("empty output must print nothing")
	}
}

func TestRunFailsOpen(t *testing.T) {
	t.Setenv("KLAIGO_HOME", "/proc/klaigo-cannot-exist")
	var out bytes.Buffer
	start := time.Now()
	Run("claude", Prompt, strings.NewReader("{not json"), &out)
	if out.Len() != 0 || time.Since(start) > Deadline+200*time.Millisecond {
		t.Fatalf("hook must fail silently and fast: %q in %s", out.String(), time.Since(start))
	}
}
