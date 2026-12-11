package load

import (
	"math"
	"testing"
	"time"

	"github.com/klaigo/klaigo/internal/store"
)

func TestWeigh(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.Local)
	cases := []struct {
		name  string
		e     Entry
		want  float64
	}{
		{"today, every day, dirty", Entry{LastHuman: now, ActiveDays: 12, Dirty: 3, Ahead: 0, State: "active"}, 1},
		{"one half-life, one day, unknown repo", Entry{LastHuman: now.AddDate(0, 0, -7), ActiveDays: 1, Dirty: -1, Ahead: -1, State: "active"}, 0.5 * 0.55},
		{"clean and pushed", Entry{LastHuman: now, ActiveDays: 10, Dirty: 0, Ahead: 0, State: "active"}, settledFactor},
		{"parked", Entry{LastHuman: now, ActiveDays: 10, Dirty: 1, State: "parked"}, parkedFactor},
		{"killed", Entry{LastHuman: now, ActiveDays: 10, Dirty: 1, State: "killed"}, 0},
		{"done", Entry{LastHuman: now, ActiveDays: 10, Dirty: 1, State: "done"}, 0},
	}
	for _, c := range cases {
		e := c.e
		weigh(&e, 7, now)
		if math.Abs(e.Weight-c.want) > 1e-9 {
			t.Errorf("%s: weight %.4f, want %.4f", c.name, e.Weight, c.want)
		}
	}
}

func TestComputeUsesTypedPrompts(t *testing.T) {
	st, err := store.Open(t.TempDir()+"/k.db", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now()
	old := now.AddDate(0, 0, -14)
	// Agent activity today, but the person last typed two weeks ago.
	_ = st.TouchSession("codex", "s1", "/nowhere/pet", old)
	_ = st.Message("codex", "u1", "s1", old, "human")
	_ = st.TouchSession("codex", "s1", "/nowhere/pet", now)
	_ = st.Message("codex", "a1", "s1", now, "agent")
	entries, total, err := Compute(st, 7, now)
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries %v err %v", entries, err)
	}
	if e := entries[0]; e.Days < 13.9 || math.Abs(total-e.Weight) > 1e-9 || e.Weight > 0.26 {
		t.Fatalf("weight should follow the last typed prompt: %+v", e)
	}
}
