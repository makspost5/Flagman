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

// confirm presses the button of the page that the opened link shows.
func (lh *localHub) confirm(link string, opts ...reqOpt) *httptest.ResponseRecorder {
	_, code, _ := strings.Cut(link, "code=")
	return lh.do("POST", localBase+"/auth/local", url.Values{"code": {code}}.Encode(), opts...)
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

	// Anyone on the machine can press: the opened page must ask, not sign the browser in.
	for range 2 {
		ask := lh.do("GET", lh.opened[0], "")
		if ask.Code != http.StatusOK || len(ask.Result().Cookies()) != 0 || !strings.Contains(ask.Body.String(), `name="code" value="`+code+`"`) {
			t.Fatalf("the link: %d, cookies %v, %s", ask.Code, ask.Result().Cookies(), ask.Body)
		}
	}
	if rec := lh.confirm(lh.opened[0], withHeader("Origin", "http://127.0.0.1:3000")); rec.Code != http.StatusForbidden || len(rec.Result().Cookies()) != 0 {
		t.Fatalf("confirmed from another port: %d", rec.Code)
	}
	in := lh.confirm(lh.opened[0], ownPage)
	if in.Code != http.StatusSeeOther || in.Header().Get("Location") != "/g/abc" || cookie(in, "flagman_session_8780") == nil {
		t.Fatalf("confirm: %d %q", in.Code, in.Header().Get("Location"))
	}
	if again := lh.confirm(lh.opened[0], ownPage); again.Code != http.StatusForbidden || len(again.Result().Cookies()) != 0 {
		t.Fatalf("the link worked twice: %d", again.Code)
	}
	if again := lh.do("GET", lh.opened[0], ""); again.Code != http.StatusForbidden {
		t.Fatalf("a used link: %d", again.Code)
	}
	if len(lh.opened) != 1 {
		t.Fatalf("confirming opened the browser: %d", len(lh.opened))
	}
}

func TestLocalOpenedLinkExpires(t *testing.T) {
	lh := newLocalHub(t, nil, t.TempDir())
	const keeps = `name="next" value="/g/abc"` // the next press still leads to the page they wanted
	lh.press("/g/abc", ownPage)
	lh.press("/g/abc", ownPage)
	lh.clock.add(LocalLinkTTL + time.Second)
	if rec := lh.do("GET", lh.opened[0], ""); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), keeps) {
		t.Errorf("page: %d %s", rec.Code, rec.Body)
	}
	if rec := lh.confirm(lh.opened[1], ownPage); rec.Code != http.StatusForbidden || len(rec.Result().Cookies()) != 0 ||
		!strings.Contains(rec.Body.String(), keeps) {
		t.Errorf("confirm: %d %s", rec.Code, rec.Body)
	}
}

// Whatever serves the link, a code that has to ask does not sign in unasked.
func TestLocalLinkIsNotTakenUnasked(t *testing.T) {
	lh := newLocalHub(t, nil, t.TempDir())
	code := lh.svc.newLocalLink("/", true)
	if _, ok := lh.svc.takeLocalLink(code, false); ok {
		t.Fatal("taken without asking")
	}
	if _, ok := lh.svc.takeLocalLink(code, true); !ok {
		t.Fatal("not there after the refusal")
	}
}

func TestLocalOpenedLinkWhenSignedIn(t *testing.T) {
	lh := newLocalHub(t, nil, t.TempDir())
	c := lh.signedIn()
	lh.press("/g/abc", ownPage) // pressed in another browser
	rec := lh.do("GET", lh.opened[0], "", withCookies(c))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/g/abc" || len(rec.Result().Cookies()) != 0 {
		t.Fatalf("%d %q %v", rec.Code, rec.Header().Get("Location"), rec.Result().Cookies())
	}
}

// The key makes the link of fm hub open, so nobody else can: it signs in at once.
func TestLocalLinkOfFmDoesNotAsk(t *testing.T) {
	lh := newLocalHub(t, nil, t.TempDir())
	old := lh.signedIn()
	lh.clock.add(2 * day)
	rec := lh.do("GET", lh.link(), "", withCookies(old))
	if got := rec.Result().Cookies(); rec.Code != http.StatusSeeOther || len(got) != 1 || got[0].Value == old.Value {
		t.Fatalf("%d %v, want one new session", rec.Code, got)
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
	if to := lh.confirm(lh.opened[0], ownPage).Header().Get("Location"); to != "/" {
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
	if rec.Code != http.StatusTooManyRequests || len(lh.opened) != 5 || !strings.Contains(rec.Body.String(), "fm hub open") ||
		strings.Contains(rec.Body.String(), "a minute") { // it may be an hour
		t.Fatalf("sixth: %d, opened %d", rec.Code, len(lh.opened))
	}
	lh.link() // fm hub open still works
	lh.clock.add(time.Minute + time.Second)
	if rec := lh.press("/", ownPage); rec.Code != http.StatusSeeOther {
		t.Fatalf("a minute later: %d", rec.Code)
	}
	for range 60 { // a program that presses all the time
		lh.clock.add(30 * time.Second)
		lh.press("/", ownPage)
	}
	if len(lh.opened) > 20 {
		t.Fatalf("%d tabs in half an hour", len(lh.opened))
	}
	lh.clock.add(time.Hour)
	if rec := lh.press("/", ownPage); rec.Code != http.StatusSeeOther {
		t.Fatalf("an hour later: %d", rec.Code)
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
		"another port":        {withHeader("Sec-Fetch-Site", "same-site"), withHeader("Sec-Fetch-Mode", "navigate")},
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
