package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/klaigo/klaigo/internal/app"
	"github.com/klaigo/klaigo/internal/store"
)

// A new user has no history at all; every page must still render.
func TestPagesRenderWithEmptyHistory(t *testing.T) {
	t.Setenv("KLAIGO_HOME", t.TempDir())
	t.Setenv("KLAIGO_NOW", "2026-12-11T22:45:00+01:00")
	st, err := store.Open(app.DBPath(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv := New(st, "tok", 7849, func(*store.Store, string, time.Time, string) error { return nil })
	for _, p := range []string{"/", "/projects", "/dump", "/morning", "/method", "/settings", "/static/app.css"} {
		r := httptest.NewRequest("GET", "http://127.0.0.1:7849"+p, nil)
		r.AddCookie(&http.Cookie{Name: cookieName, Value: "tok"})
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Errorf("%s: %d %s", p, w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "ZgotmplZ") || strings.Contains(w.Body.String(), "<no value>") {
			t.Errorf("%s: template rendered an unsafe or missing value", p)
		}
	}
	r := httptest.NewRequest("GET", "http://127.0.0.1:7849/", nil)
	r.AddCookie(&http.Cookie{Name: cookieName, Value: "tok"})
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, r)
	if !strings.Contains(w.Body.String(), "No agent history yet") {
		t.Error("dashboard lacks the empty-history welcome")
	}
}

func TestHostAndCookieChecks(t *testing.T) {
	t.Setenv("KLAIGO_HOME", t.TempDir())
	st, err := store.Open(app.DBPath(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv := New(st, "tok", 7849, nil)
	for _, c := range []struct {
		url, cookie string
		want        int
	}{
		{"http://evil.example:7849/", "tok", 403},
		{"http://127.0.0.1:7849/", "", 401},
		{"http://127.0.0.1:7849/", "wrong", 401},
		{"http://127.0.0.1:7849/healthz", "", 200},
	} {
		r := httptest.NewRequest("GET", c.url, nil)
		if c.cookie != "" {
			r.AddCookie(&http.Cookie{Name: cookieName, Value: c.cookie})
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%s cookie %q: %d, want %d", c.url, c.cookie, w.Code, c.want)
		}
	}
}
