package graphs

// Pure rules of the journal (protocol "Journal entries"): kinds and channels, the body of an
// entry, paging, moves. Table tests in journal_rules_test.go and moves_test.go.

import (
	"bytes"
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

// kindMove asks to change an item's status or stage (protocol "Moves from the web").
const kindMove = "move"

// channelKinds is "Who may write what": the kinds each channel may write.
var channelKinds = map[string]map[string]bool{
	viaAgent: {"decision": true, "question": true, "answer": true, "handoff": true, "blocker": true},
	viaWeb:   {"answer": true, "comment": true, kindMove: true},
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

// statuses an item may have (snapshot-fields.json, items[].status).
var statuses = map[string]bool{"todo": true, "doing": true, "wait-me": true, "review": true, "done": true}

// place is where an item is: its status and the last stage it reached.
type place struct {
	Status string `json:"status"`
	Stage  int64  `json:"stage"`
}

// moveInfo is the move field of a move entry: the item in snapshot rev, and what was asked.
type moveInfo struct {
	From place `json:"from"`
	To   place `json:"to"`
	Rev  int64 `json:"rev"`
}

// placesOf reads the place of every item of a stored snapshot, and how many stages it has.
func placesOf(snapshot []byte) (map[string]place, int, error) {
	var s struct {
		Stages []json.RawMessage `json:"stages"`
		Items  []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Stage  int64  `json:"stage"`
		} `json:"items"`
	}
	if err := json.Unmarshal(snapshot, &s); err != nil {
		return nil, 0, err
	}
	out := make(map[string]place, len(s.Items))
	for _, it := range s.Items {
		out[it.ID] = place{Status: it.Status, Stage: it.Stage}
	}
	return out, len(s.Stages), nil
}

// sameStages reports whether two stored snapshots have the same list of stages. The hub
// stores snapshots re-encoded, so equal lists are equal bytes.
func sameStages(a, b []byte) (bool, error) {
	var x, y struct {
		Stages json.RawMessage `json:"stages"`
	}
	if err := json.Unmarshal(a, &x); err != nil {
		return false, err
	}
	if err := json.Unmarshal(b, &y); err != nil {
		return false, err
	}
	return bytes.Equal(x.Stages, y.Stages), nil
}

// decideMove checks a move of item against the current snapshot (its places and number of
// stages): status and stage, when set, replace the item's; the stage must be in range, and
// something must change.
func decideMove(places map[string]place, stages int, item string, status *string, stage *int64) (place, place, *Problem) {
	from, ok := places[item]
	if !ok {
		return place{}, place{}, &Problem{Code: "invalid", Field: "item"}
	}
	to := from
	if status != nil {
		to.Status = *status
	}
	if stage != nil {
		if *stage < -1 || *stage >= int64(stages) {
			return place{}, place{}, &Problem{Code: "invalid", Field: "stage"}
		}
		to.Stage = *stage
	}
	if to == from {
		return place{}, place{}, &Problem{Code: "invalid", Field: "status"}
	}
	return from, to, nil
}
