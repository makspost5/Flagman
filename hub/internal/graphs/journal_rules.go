package graphs

// Pure rules of the journal (protocol "Journal entries"): kinds and channels, the body of an
// entry, paging. Table tests in journal_rules_test.go.

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/makspost5/Flagman/hub/internal/auth"
)

// Limits of the journal.
const (
	EntryBody   = 4096 // bytes of UTF-8 in an entry's body
	HideReason  = 500  // characters of the reason for hiding
	EntriesPage = 500  // entries in one GET at most
	defaultPage = 200  // entries in one GET when limit is not given
)

// Channels: how an entry was written, from the credentials.
const (
	viaAgent = "agent" // fm, with a bearer token
	viaWeb   = "web"   // the web pages
)

// kindHide is the hub's own record that an entry was hidden; nobody may write it.
const kindHide = "hide"

// channelKinds is "Who may write what": the kinds each channel may write.
var channelKinds = map[string]map[string]bool{
	viaAgent: {"decision": true, "question": true, "answer": true, "handoff": true, "blocker": true},
	viaWeb:   {"answer": true, "comment": true},
}

// channel is the via of a request by who.
func channel(who auth.Identity) string {
	if who.Kind == auth.Bearer {
		return viaAgent
	}
	return viaWeb
}

// knownKind reports a kind a person may write through some channel.
func knownKind(kind string) bool {
	return channelKinds[viaAgent][kind] || channelKinds[viaWeb][kind]
}

// blank reports a text of white space and zero-width characters only.
func blank(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool {
		return !unicode.IsSpace(r) && !(r >= 0x200b && r <= 0x200d) && r != 0x2060 && r != 0xfeff
	}) < 0
}

// checkEntryBody returns the problem with an entry's body, or nil.
func checkEntryBody(s string) *Problem {
	switch {
	case blank(s) || hasControl(s):
		return &Problem{Code: "invalid", Field: "body"}
	case len(s) > EntryBody:
		return &Problem{Code: "too_long", Field: "body", Max: EntryBody}
	}
	return nil
}

// checkReason returns the problem with the reason for hiding, or nil.
func checkReason(s string) *Problem {
	switch {
	case hasControl(s):
		return &Problem{Code: "invalid", Field: "reason"}
	case utf8.RuneCountInString(s) > HideReason:
		return &Problem{Code: "too_long", Field: "reason", Max: HideReason}
	}
	return nil
}

var wholeNumber = regexp.MustCompile(`^[0-9]+$`)

// atLeast reads a whole number; one too large for int64 counts as the largest.
func atLeast(s string) (int64, bool) {
	if !wholeNumber.MatchString(s) {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return math.MaxInt64, true
	}
	return n, true
}

// pageOf reads since and limit of GET entries; given says whether each was in the query.
// It returns the field at fault, or "".
func pageOf(since string, sinceGiven bool, limit string, limitGiven bool) (int64, int, string) {
	from, n := int64(0), defaultPage
	if sinceGiven {
		var ok bool
		if from, ok = atLeast(since); !ok {
			return 0, 0, "since"
		}
	}
	if limitGiven {
		l, ok := atLeast(limit)
		if !ok || l < 1 {
			return 0, 0, "limit"
		}
		n = int(min(l, EntriesPage))
	}
	return from, n, ""
}

// seqOf reads the seq of an entry from the path: a whole number of 1 or more.
func seqOf(s string) (int64, bool) {
	n, ok := atLeast(s)
	return n, ok && n > 0
}

// itemIDs are the ids of the items of a stored snapshot.
func itemIDs(snapshot string) (map[string]bool, error) {
	var s struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(snapshot), &s); err != nil {
		return nil, err
	}
	ids := make(map[string]bool, len(s.Items))
	for _, it := range s.Items {
		ids[it.ID] = true
	}
	return ids, nil
}
