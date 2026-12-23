package auth

import (
	"net/http"
	"testing"
	"time"
)

const day = 24 * time.Hour

// signedIn opens a one-time link and returns the browser's session cookie.
func (lh *localHub) signedIn() *http.Cookie {
	lh.t.Helper()
	c := cookie(lh.do("GET", lh.link(), ""), "flagman_session_8780")
	if c == nil {
		lh.t.Fatal("no session cookie")
	}
	return c
}

func (lh *localHub) visit(c *http.Cookie) (who, *http.Cookie) {
	lh.t.Helper()
	rec := lh.do("GET", localBase+"/whoami", "", withCookies(c))
	return lh.whoami(withHost("127.0.0.1:8780"), withCookies(c)), cookie(rec, "flagman_session_8780")
}

func TestLocalSessionLength(t *testing.T) {
	lh := newLocalHub(t, nil, t.TempDir())
	c := lh.signedIn()
	if c.MaxAge != int(90*day/time.Second) {
		t.Fatalf("cookie lives %d s, want 90 days", c.MaxAge)
	}
	lh.clock.add(90*day - time.Minute)
	if w, _ := lh.visit(c); w.Via != "session" {
		t.Fatalf("after almost 90 days: %+v", w)
	}
}

func TestLocalSessionEndsWithoutUse(t *testing.T) {
	lh := newLocalHub(t, nil, t.TempDir())
	c := lh.signedIn()
	lh.clock.add(90*day + time.Minute)
	if w, renewed := lh.visit(c); w.Via != "" || renewed != nil {
		t.Fatalf("after 90 days without use: %+v, cookie %v", w, renewed)
	}
}

func TestLocalSessionRenews(t *testing.T) {
	lh := newLocalHub(t, nil, t.TempDir())
	c := lh.signedIn()
	if _, renewed := lh.visit(c); renewed != nil {
		t.Fatal("renewed at once: every request would write to the database")
	}
	for range 6 { // half a year of a visit a month
		lh.clock.add(30 * day)
		w, renewed := lh.visit(c)
		if w.Via != "session" {
			t.Fatalf("the session ended in use: %+v", w)
		}
		if renewed == nil || renewed.Value != c.Value || renewed.MaxAge != int(90*day/time.Second) || !renewed.HttpOnly {
			t.Fatalf("renewed cookie: %+v", renewed)
		}
		if _, again := lh.visit(c); again != nil {
			t.Fatal("renewed twice in a day")
		}
	}
}

func TestLocalSessionOfAnOlderHubRenews(t *testing.T) {
	lh := newLocalHub(t, nil, t.TempDir())
	lh.svc.cfg.SessionTTL = 12 * time.Hour // what hubs up to 2.3 gave
	c := lh.signedIn()
	lh.svc.cfg.SessionTTL = LocalSessionTTL
	if _, renewed := lh.visit(c); renewed == nil {
		t.Fatal("not renewed")
	}
	lh.clock.add(2 * day)
	if w, _ := lh.visit(c); w.Via != "session" {
		t.Fatalf("two days later: %+v", w)
	}
}

func TestLocalSignOutIsNotUndoneByRenewal(t *testing.T) {
	lh := newLocalHub(t, nil, t.TempDir())
	c := lh.signedIn()
	lh.clock.add(2 * day)
	rec := lh.do("POST", localBase+"/auth/signout", "", withCookies(c), withHeader("Origin", localBase))
	if got := rec.Result().Cookies(); len(got) != 1 || got[0].MaxAge >= 0 {
		t.Fatalf("sign-out sets %v", got)
	}
	if w, _ := lh.visit(c); w.Via != "" {
		t.Fatalf("after the sign-out: %+v", w)
	}
}

func TestTeamSessionDoesNotRenew(t *testing.T) {
	const pw = "correct horse battery staple"
	h := newHub(t, nil, func(c *Config) { c.EmergencyPassword = pw })
	rec := h.do("POST", "/auth/emergency", "password=correct+horse+battery+staple", withHeader("Origin", base))
	c := cookie(rec, "__Host-flagman_session")
	if c == nil || c.MaxAge != int(12*time.Hour/time.Second) {
		t.Fatalf("team hub's cookie: %+v", c)
	}
	h.clock.add(11 * time.Hour)
	if got := cookie(h.do("GET", "/whoami", "", withCookies(c)), "__Host-flagman_session"); got != nil {
		t.Fatalf("renewed: %+v", got)
	}
	h.clock.add(2 * time.Hour)
	if w := h.whoami(withCookies(c)); w.Via != "" {
		t.Fatalf("a team session outlived 12 hours: %+v", w)
	}
}
