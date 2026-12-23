package auth

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

var (
	ownPage = withHeader("Origin", localBase)
	// what a browser sends when the person follows a link of the hub's own page
	ownLink = func(r *http.Request) {
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Sec-Fetch-Mode", "navigate")
	}
)

func (lh *localHub) press(next string, opts ...reqOpt) *httptest.ResponseRecorder {
	return lh.do("POST", localBase+"/auth/local", url.Values{"next": {next}}.Encode(), opts...)
}

func TestLocalOpen(t *testing.T) {
	lh := newLocalHub(t, nil, t.TempDir())
	if page := lh.do("GET", localBase+"/signin?next=/g/abc", "").Body.String(); !strings.Contains(page, `action="/auth/local"`) ||
		!strings.Contains(page, `name="next" value="/g/abc"`) {
		t.Fatalf("no button on the sign-in page: %s", page)
	}
	rec := lh.press("/g/abc", ownPage)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/signin?next=%2Fg%2Fabc&opened=1" {
		t.Fatalf("press: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if len(lh.opened) != 1 || !strings.HasPrefix(lh.opened[0], localBase+"/auth/local?code=") {
		t.Fatalf("opened %q", lh.opened)
	}
	if len(rec.Result().Cookies()) != 0 {
		t.Fatal("whoever pressed the button is signed in")
	}
	code := strings.TrimPrefix(lh.opened[0], localBase+"/auth/local?code=")
	after := lh.do("GET", localBase+rec.Header().Get("Location"), "")
	if strings.Contains(rec.Body.String()+after.Body.String(), code) || strings.Contains(rec.Header().Get("Location"), code) {
		t.Fatal("the answer gives the link away")
	}
	if !strings.Contains(after.Body.String(), "default browser") || !strings.Contains(after.Body.String(), "fm hub open") {
		t.Fatalf("page after the press: %s", after.Body)
	}
	if len(lh.opened) != 1 {
		t.Fatal("the page opened the browser again")
	}

	in := lh.do("GET", lh.opened[0], "")
	if in.Code != http.StatusSeeOther || in.Header().Get("Location") != "/g/abc" || cookie(in, "flagman_session_8780") == nil {
		t.Fatalf("the link: %d %q", in.Code, in.Header().Get("Location"))
	}
	if again := lh.do("GET", lh.opened[0], ""); again.Code != http.StatusForbidden {
		t.Fatalf("the link worked twice: %d", again.Code)
	}
}

func TestLocalOpenNeedsOwnPages(t *testing.T) {
	lh := newLocalHub(t, nil, t.TempDir())
	for name, o := range map[string][]reqOpt{
		"nothing":      nil,
		"another site": {withHeader("Origin", "https://evil.example")},
		"another port": {withHeader("Origin", "http://127.0.0.1:9999")},
		"null, cross":  {withHeader("Origin", "null"), withHeader("Sec-Fetch-Site", "cross-site")},
	} {
		if rec := lh.press("/", o...); rec.Code != http.StatusForbidden {
			t.Errorf("%s: %d", name, rec.Code)
		}
	}
	if rec := lh.press("/", ownPage, withHost("evil.example:8780")); rec.Code != http.StatusMisdirectedRequest {
		t.Errorf("another host: %d", rec.Code)
	}
	if len(lh.opened) != 0 {
		t.Fatalf("opened %q", lh.opened)
	}
}

func TestLocalOpenNextStaysOnTheHub(t *testing.T) {
	lh := newLocalHub(t, nil, t.TempDir())
	lh.press("https://evil.example/", ownPage)
	if len(lh.opened) != 1 {
		t.Fatalf("opened %q", lh.opened)
	}
	if to := lh.do("GET", lh.opened[0], "").Header().Get("Location"); to != "/" {
		t.Fatalf("leads to %q", to)
	}
}

func TestLocalOpenLimit(t *testing.T) {
	lh := newLocalHub(t, nil, t.TempDir())
	for i := range 5 {
		if rec := lh.press("/", ownPage); rec.Code != http.StatusSeeOther {
			t.Fatalf("press %d: %d", i+1, rec.Code)
		}
	}
	rec := lh.press("/", ownPage)
	if rec.Code != http.StatusTooManyRequests || len(lh.opened) != 5 || !strings.Contains(rec.Body.String(), "minute") {
		t.Fatalf("sixth: %d, opened %d", rec.Code, len(lh.opened))
	}
	lh.link() // fm hub open still works
	lh.clock.add(time.Minute + time.Second)
	if rec := lh.press("/", ownPage); rec.Code != http.StatusSeeOther {
		t.Fatalf("a minute later: %d", rec.Code)
	}
}

func TestLocalOpenFails(t *testing.T) {
	lh := newLocalHub(t, nil, t.TempDir())
	lh.openErr = errors.New("no desktop")
	rec := lh.press("/g/abc", ownPage)
	page := rec.Body.String()
	if rec.Code != http.StatusInternalServerError || !strings.Contains(page, "fm hub open") ||
		!strings.Contains(page, `value="/g/abc"`) {
		t.Fatalf("%d %s", rec.Code, page)
	}
	if rec := lh.do("GET", lh.opened[0], ""); rec.Code != http.StatusForbidden {
		t.Fatalf("a link that was not opened still works: %d", rec.Code)
	}
}

func TestLocalSignInGo(t *testing.T) {
	lh := newLocalHub(t, nil, t.TempDir())
	const page = localBase + "/signin?go=1&next=/g/abc"
	for name, o := range map[string][]reqOpt{
		"typed or bookmarked": {withHeader("Sec-Fetch-Site", "none"), withHeader("Sec-Fetch-Mode", "navigate")},
		"another site":        {withHeader("Sec-Fetch-Site", "cross-site"), withHeader("Sec-Fetch-Mode", "navigate")},
		"an old browser":      nil,
		"a picture":           {withHeader("Sec-Fetch-Site", "same-origin"), withHeader("Sec-Fetch-Mode", "no-cors")},
		"a prefetch":          {ownLink, withHeader("Sec-Purpose", "prefetch")},
	} {
		if rec := lh.do("GET", page, "", o...); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `action="/auth/local"`) {
			t.Errorf("%s: %d, want the page with the button", name, rec.Code)
		}
	}
	if len(lh.opened) != 0 {
		t.Fatalf("opened %q", lh.opened)
	}
	rec := lh.do("GET", page, "", ownLink)
	// The redirect takes go=1 out of the history: reload and Back do not open the browser again.
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/signin?next=%2Fg%2Fabc&opened=1" || len(lh.opened) != 1 {
		t.Fatalf("%d %q, opened %d", rec.Code, rec.Header().Get("Location"), len(lh.opened))
	}
}

func TestLocalOpenSignedIn(t *testing.T) {
	lh := newLocalHub(t, nil, t.TempDir())
	c := lh.signedIn()
	if rec := lh.press("/g/abc", ownPage, withCookies(c)); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/g/abc" {
		t.Fatalf("press: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if rec := lh.do("GET", localBase+"/signin?go=1&next=/g/abc", "", ownLink, withCookies(c)); rec.Code != http.StatusSeeOther ||
		rec.Header().Get("Location") != "/g/abc" {
		t.Fatalf("go: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if len(lh.opened) != 0 {
		t.Fatal("opened the browser for someone who is signed in")
	}
}

func TestLocalSignOutStaysOut(t *testing.T) {
	lh := newLocalHub(t, nil, t.TempDir())
	rec := lh.do("POST", localBase+"/auth/signout", "", withCookies(lh.signedIn()), ownPage)
	to := rec.Header().Get("Location")
	if after := lh.do("GET", localBase+to, "", ownLink); after.Code != http.StatusOK || len(lh.opened) != 0 {
		t.Fatalf("%s after the sign-out: %d, opened %d", to, after.Code, len(lh.opened))
	}
}

func TestTeamHubHasNoLocalButton(t *testing.T) {
	h := newHub(t, nil, nil)
	rec := h.do("GET", "/signin?go=1&opened=1", "", ownLink)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "/auth/local") ||
		strings.Contains(rec.Body.String(), "default browser") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}
