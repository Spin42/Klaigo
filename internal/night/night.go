// Package night maps wall-clock times onto the user's declared nights.
//
// A night is named by the date of its evening: activity between noon and
// the next noon belongs to the same night. Times follow the machine's
// local time zone.
package night

import (
	"fmt"
	"time"

	"github.com/klaigo/klaigo/internal/app"
)

const morningViewEndHour = 14

type Night struct {
	Key      string    // evening date, YYYY-MM-DD
	Evening  time.Time // local midnight starting the evening date
	Bedtime  time.Time
	WindDown time.Time
	End      time.Time // the morning hour on the following day
}

// Of returns the night that t belongs to.
func Of(t time.Time, s app.Settings, leadMinutes int) Night {
	t = t.Local()
	d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local)
	if t.Hour() < 12 {
		d = d.AddDate(0, 0, -1)
	}
	return ForEvening(d, s, leadMinutes)
}

// ForEvening builds the night whose evening is on day d.
// Upcoming is the night a person means by "tonight": the current night until
// its morning, and the coming evening from then on.
func Upcoming(t time.Time, s app.Settings, leadMinutes int) Night {
	n := Of(t, s, leadMinutes)
	if !t.Before(n.End) {
		t = t.Local()
		return ForEvening(time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local), s, leadMinutes)
	}
	return n
}

func ForEvening(d time.Time, s app.Settings, leadMinutes int) Night {
	clock := s.BedtimeWeekday
	if wd := d.Weekday(); wd == time.Friday || wd == time.Saturday {
		clock = s.BedtimeWeekend
	}
	h, m := parseClock(clock)
	bed := time.Date(d.Year(), d.Month(), d.Day(), h, m, 0, 0, time.Local)
	if h < 12 {
		bed = bed.AddDate(0, 0, 1)
	}
	next := d.AddDate(0, 0, 1)
	return Night{
		Key:      d.Format("2006-01-02"),
		Evening:  d,
		Bedtime:  bed,
		WindDown: bed.Add(-time.Duration(leadMinutes) * time.Minute),
		End:      time.Date(next.Year(), next.Month(), next.Day(), s.MorningHour, 0, 0, 0, time.Local),
	}
}

// InWindDown reports whether t falls between wind-down and the end of the night.
func (n Night) InWindDown(t time.Time) bool {
	return !t.Before(n.WindDown) && t.Before(n.End)
}

// IsLate reports whether t falls after the declared bedtime of its night.
func (n Night) IsLate(t time.Time) bool {
	return !t.Before(n.Bedtime) && t.Before(n.End)
}

// MorningKey returns the date key of the morning t falls in, or "" when t
// is outside the morning view window.
func MorningKey(t time.Time, s app.Settings) string {
	t = t.Local()
	if t.Hour() < s.MorningHour || t.Hour() >= morningViewEndHour {
		return ""
	}
	return t.Format("2006-01-02")
}

func parseClock(c string) (int, int) {
	var h, m int
	if _, err := fmt.Sscanf(c, "%d:%d", &h, &m); err != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 23, 30
	}
	return h, m
}

// ValidClock reports whether c is a valid HH:MM clock time.
func ValidClock(c string) bool {
	var h, m int
	_, err := fmt.Sscanf(c, "%d:%d", &h, &m)
	return err == nil && h >= 0 && h <= 23 && m >= 0 && m <= 59
}
