package graphs

import (
	"math"
	"strings"
	"testing"

	"github.com/makspost5/Flagman/hub/internal/auth"
)

func TestEntryBodyRules(t *testing.T) {
	for _, c := range []struct {
		body, code string
	}{
		{"ok", ""},
		{"line\n\ttab", ""},
		{strings.Repeat("ж", EntryBody/2), ""},
		{strings.Repeat("ж", EntryBody/2) + "a", "too_long"},
		{"", "invalid"},
		{" \n\t\u00a0\u3000", "invalid"},
		{"\u200b\u200c\u200d\u2060\ufeff", "invalid"},
		{"a\u200bb", ""},
		{"a\rb", "invalid"},
		{"a\u001bb", "invalid"},
		{"a\u0085b", "invalid"},
		{"a\u202eb", "invalid"},
		{"a\u2066b", "invalid"},
	} {
		p := checkEntryBody(c.body)
		code := ""
		if p != nil {
			code = p.Code
		}
		if code != c.code {
			t.Errorf("%q: %q, want %q", c.body, code, c.code)
		}
	}
}

func TestReasonRules(t *testing.T) {
	for _, c := range []struct {
		reason, code string
	}{
		{"", ""}, {strings.Repeat("ж", HideReason), ""}, {strings.Repeat("ж", HideReason+1), "too_long"},
		{"a\u0007", "invalid"},
	} {
		code := ""
		if p := checkReason(c.reason); p != nil {
			code = p.Code
		}
		if code != c.code {
			t.Errorf("%q: %q, want %q", c.reason, code, c.code)
		}
	}
}

func TestPageOf(t *testing.T) {
	for _, c := range []struct {
		since      string
		sinceGiven bool
		limit      string
		limitGiven bool
		from       int64
		n          int
		bad        string
	}{
		{"", false, "", false, 0, 200, ""},
		{"7", true, "3", true, 7, 3, ""},
		{"0", true, "500", true, 0, 500, ""},
		{"0", true, "501", true, 0, 500, ""},
		{"99999999999999999999", true, "99999999999999999999", true, math.MaxInt64, 500, ""},
		{"", true, "", false, 0, 0, "since"},
		{"-1", true, "", false, 0, 0, "since"},
		{"+1", true, "", false, 0, 0, "since"},
		{"1.0", true, "", false, 0, 0, "since"},
		{"0", true, "0", true, 0, 0, "limit"},
		{"0", true, "", true, 0, 0, "limit"},
		{"0", true, "1e3", true, 0, 0, "limit"},
	} {
		from, n, bad := pageOf(c.since, c.sinceGiven, c.limit, c.limitGiven)
		if from != c.from || n != c.n || bad != c.bad {
			t.Errorf("%+v: %d %d %q", c, from, n, bad)
		}
	}
}

func TestSeqOf(t *testing.T) {
	for s, want := range map[string]bool{"1": true, "42": true, "0": false, "-1": false, "x": false, "": false, "1.0": false} {
		if _, ok := seqOf(s); ok != want {
			t.Errorf("%q: %v", s, ok)
		}
	}
}

func TestChannelKinds(t *testing.T) {
	if channel(auth.Identity{Kind: auth.Bearer}) != viaAgent || channel(auth.Identity{Kind: auth.Web}) != viaWeb {
		t.Fatal("channel")
	}
	for kind, want := range map[string]bool{"decision": true, "question": true, "answer": true, "handoff": true,
		"blocker": true, "comment": true, "move": true, "hide": false, "note": false, "": false} {
		if knownKind(kind) != want {
			t.Errorf("%q: %v", kind, !want)
		}
	}
	if channelKinds[viaWeb]["decision"] || channelKinds[viaAgent]["comment"] || !channelKinds[viaWeb]["answer"] ||
		channelKinds[viaAgent][kindMove] || !channelKinds[viaWeb][kindMove] {
		t.Fatal("who may write what")
	}
}

func TestItemIDs(t *testing.T) {
	ids, err := itemIDs(`{"items":[{"id":"A1"},{"id":"B2"}]}`)
	if err != nil || !ids["A1"] || !ids["B2"] || ids["C3"] || len(ids) != 2 {
		t.Fatalf("%v %v", ids, err)
	}
	if ids, err := itemIDs(`{"version":1}`); err != nil || len(ids) != 0 {
		t.Fatalf("no items: %v %v", ids, err)
	}
}
