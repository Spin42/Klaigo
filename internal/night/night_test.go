package night

import (
	"testing"
	"time"

	"github.com/spin42/klaigo/internal/app"
)

func at(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, time.Local)
	if err != nil {
		panic(err)
	}
	return t
}

func TestNightBoundaries(t *testing.T) {
	s := app.DefaultSettings() // weekday 23:30, weekend 00:30, morning 06:00
	cases := []struct {
		now, key, bed, wind string
		in, late            bool
	}{
		// Thursday evening: weekday bedtime the same evening.
		{"2026-12-10 22:00", "2026-12-10", "2026-12-10 23:30", "2026-12-10 23:00", false, false},
		{"2026-12-10 23:10", "2026-12-10", "2026-12-10 23:30", "2026-12-10 23:00", true, false},
		{"2026-12-11 01:00", "2026-12-10", "2026-12-10 23:30", "2026-12-10 23:00", true, true},
		{"2026-12-11 07:00", "2026-12-10", "2026-12-10 23:30", "2026-12-10 23:00", false, false},
		// Friday evening: weekend bedtime after midnight.
		{"2026-12-11 23:59", "2026-12-11", "2026-12-12 00:30", "2026-12-12 00:00", false, false},
		{"2026-12-12 00:10", "2026-12-11", "2026-12-12 00:30", "2026-12-12 00:00", true, false},
	}
	for _, c := range cases {
		n := Of(at(c.now), s, 30)
		if n.Key != c.key || !n.Bedtime.Equal(at(c.bed)) || !n.WindDown.Equal(at(c.wind)) {
			t.Errorf("%s: got key %s bed %s wind %s", c.now, n.Key, n.Bedtime, n.WindDown)
		}
		if n.InWindDown(at(c.now)) != c.in || n.IsLate(at(c.now)) != c.late {
			t.Errorf("%s: in=%v late=%v", c.now, n.InWindDown(at(c.now)), n.IsLate(at(c.now)))
		}
	}
}

func TestMorningKey(t *testing.T) {
	s := app.DefaultSettings()
	if k := MorningKey(at("2026-12-11 05:59"), s); k != "" {
		t.Errorf("before morning: %q", k)
	}
	if k := MorningKey(at("2026-12-11 09:00"), s); k != "2026-12-11" {
		t.Errorf("morning: %q", k)
	}
	if k := MorningKey(at("2026-12-11 15:00"), s); k != "" {
		t.Errorf("afternoon: %q", k)
	}
}

func TestUpcoming(t *testing.T) {
	s := app.DefaultSettings() // morning 06:00
	for now, key := range map[string]string{
		"2026-12-11 01:00": "2026-12-10", // still last night
		"2026-12-11 05:59": "2026-12-10",
		"2026-12-11 06:00": "2026-12-11", // morning: tonight is Friday
		"2026-12-11 09:43": "2026-12-11",
		"2026-12-11 21:00": "2026-12-11",
	} {
		if got := Upcoming(at(now), s, 30).Key; got != key {
			t.Errorf("Upcoming(%s) = %s, want %s", now, got, key)
		}
	}
}
