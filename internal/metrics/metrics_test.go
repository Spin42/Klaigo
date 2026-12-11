package metrics

import (
	"strings"
	"testing"
	"time"

	"github.com/spin42/klaigo/internal/app"
	"github.com/spin42/klaigo/internal/store"
)

func TestBuildFromSyntheticWeek(t *testing.T) {
	t.Setenv("KLAIGO_HOME", t.TempDir())
	st, err := store.Open(app.DBPath(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := app.DefaultSettings() // weekday bedtime 23:30, weekend 00:30, morning 06:00
	s.MorningHour = 8
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.Local) // Friday noon
	add := func(id string, at time.Time, dir string) {
		_ = st.TouchSession("claude", "s-"+dir, dir, at)
		_ = st.Message("claude", id, "s-"+dir, at, "human")
	}
	// Mon to Thu evenings of this week: work until 00:30, past the 23:30 bedtime,
	// alternating between two projects.
	for d := 0; d < 4; d++ {
		ev := time.Date(2026, 12, 7+d, 0, 0, 0, 0, time.Local)
		for i, h := range []float64{20, 21, 22, 23, 24.5} {
			dir := "/p/a"
			if i%2 == 1 {
				dir = "/p/b"
			}
			add(ev.Format("0102")+string(rune('a'+i)), ev.Add(time.Duration(h*float64(time.Hour))), dir)
		}
		// A prompt at 07:30 belongs to the next morning, not to the evening.
		add(ev.Format("0102")+"m", ev.Add(31*time.Hour+30*time.Minute), "/p/a")
	}
	d, err := Build(st, s, now)
	if err != nil {
		t.Fatal(err)
	}
	var late, reg Indicator
	for _, ind := range d.Indicators {
		switch ind.Key {
		case "late":
			late = ind
		case "regularity":
			reg = ind
		}
	}
	if late.Value != "4" || late.Level != High {
		t.Errorf("late nights: %+v", late)
	}
	for _, n := range d.Nights {
		if n.Prompts > 0 && n.Last.Hour() != 0 {
			t.Errorf("night %s ends at %s; the 07:30 prompt must not extend it", n.Night.Key, n.Last.Format("15:04"))
		}
	}
	if reg.Level != Unknown { // only four evenings, five are needed
		t.Errorf("regularity with four evenings: %+v", reg)
	}
	if d.Status != High {
		t.Errorf("status %v, want High (a core indicator is high)", d.Status)
	}
	if !strings.Contains(d.Tonight.Forecast, "Friday") {
		t.Errorf("forecast: %q", d.Tonight.Forecast)
	}
}

func TestMinutes(t *testing.T) {
	for in, want := range map[float64]string{45: "45 min", 60: "1 h", 268: "4 h 28", -42: "42 min"} {
		if got := minutes(in); got != want {
			t.Errorf("minutes(%v) = %q, want %q", in, got, want)
		}
	}
}
