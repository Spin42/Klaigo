// Package app holds klaigo's file locations, user settings and the cached
// policy that hooks read when the daemon is down.
package app

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Home is the single directory holding every klaigo file: database,
// settings, policy cache, access token and hook spool. Removing it removes
// all klaigo data.
func Home() string {
	if h := os.Getenv("KLAIGO_HOME"); h != "" {
		return h
	}
	if x := os.Getenv("XDG_DATA_HOME"); x != "" {
		return filepath.Join(x, "klaigo")
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".local", "share", "klaigo")
}

func DBPath() string       { return filepath.Join(Home(), "klaigo.db") }
func SettingsPath() string { return filepath.Join(Home(), "settings.json") }
func PolicyPath() string   { return filepath.Join(Home(), "policy.json") }
func TokenPath() string    { return filepath.Join(Home(), "token") }
func SpoolPath() string    { return filepath.Join(Home(), "spool.jsonl") }

func EnsureHome() error { return os.MkdirAll(Home(), 0o700) }

// Now returns the current time. KLAIGO_NOW (RFC 3339) overrides it so the
// night loop can be exercised at any hour.
func Now() time.Time {
	if v := os.Getenv("KLAIGO_NOW"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			return t.Local()
		}
	}
	return time.Now()
}

// Settings are declared by the user; there is no universal threshold.
type Settings struct {
	BedtimeWeekday string `json:"bedtime_weekday"` // "HH:MM", Sunday to Thursday nights
	BedtimeWeekend string `json:"bedtime_weekend"` // "HH:MM", Friday and Saturday nights
	LeadMinutes    int    `json:"lead_minutes"`    // 0 = derive from turn durations
	MorningHour    int    `json:"morning_hour"`    // the night ends and the morning view starts
	WindDown       bool   `json:"wind_down"`       // master switch for the night loop
	Steering       bool   `json:"steering"`        // one context line to the model
	Desktop        bool   `json:"desktop"`         // desktop notification
	ActiveLimit    int    `json:"active_limit"`
	DumpRetention  int    `json:"dump_retention_days"`
	LoadHalfLife   int    `json:"load_half_life_days"` // a project's weight halves after this many idle days
	Port           int    `json:"port"`
}

func DefaultSettings() Settings {
	return Settings{
		BedtimeWeekday: "23:30",
		BedtimeWeekend: "00:30",
		MorningHour:    6,
		WindDown:       true,
		Steering:       true,
		Desktop:        true,
		ActiveLimit:    3,
		DumpRetention:  30,
		LoadHalfLife:   7,
		Port:           7849,
	}
}

func LoadSettings() Settings {
	s := DefaultSettings()
	if b, err := os.ReadFile(SettingsPath()); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

func SaveSettings(s Settings) error {
	if err := EnsureHome(); err != nil {
		return err
	}
	return WriteJSON(SettingsPath(), s)
}

// Policy is derived by the daemon and cached on disk so that a hook can
// decide without talking to the daemon.
type Policy struct {
	LeadMinutes int       `json:"lead_minutes"`
	ComputedAt  time.Time `json:"computed_at"`
}

func LoadPolicy() (Policy, bool) {
	var p Policy
	b, err := os.ReadFile(PolicyPath())
	if err != nil {
		return p, false
	}
	return p, json.Unmarshal(b, &p) == nil
}

func SavePolicy(p Policy) error { return WriteJSON(PolicyPath(), p) }

// EffectiveLead is the wind-down lead time in minutes: the user's value when
// declared, otherwise the daemon's derived value, otherwise a fixed default.
func EffectiveLead(s Settings) int {
	if s.LeadMinutes > 0 {
		return s.LeadMinutes
	}
	if p, ok := LoadPolicy(); ok && p.LeadMinutes > 0 {
		return p.LeadMinutes
	}
	return 30
}

// Token guards the local web UI against other local users and against
// DNS-rebinding pages in the browser.
func Token() (string, error) {
	if b, err := os.ReadFile(TokenPath()); err == nil {
		if t := strings.TrimSpace(string(b)); t != "" {
			return t, nil
		}
	}
	if err := EnsureHome(); err != nil {
		return "", err
	}
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	t := hex.EncodeToString(buf)
	return t, os.WriteFile(TokenPath(), []byte(t+"\n"), 0o600)
}

// URL is the address of a UI page, routed through the token login path.
func URL(s Settings, page string) string {
	t, _ := Token()
	return "http://127.0.0.1:" + strconv.Itoa(s.Port) + "/k/" + t + "/" + strings.TrimPrefix(page, "/")
}

func WriteJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
