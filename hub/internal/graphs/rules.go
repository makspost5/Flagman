package graphs

// Pure rules of the snapshot channel: no HTTP, no database. Table tests in rules_test.go.

import (
	"crypto/rand"
	"regexp"
	"strconv"
	"time"

	"github.com/makspost5/Flagman/hub/internal/store"
)

var (
	graphID        = regexp.MustCompile(`^[a-z0-9]{1,64}$`)
	idempotencyKey = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

// write is what a PUT of a snapshot does (protocol "PUT snapshot").
type write int

const (
	writeNew      write = iota // store it as the next revision
	writeSame                  // the content is already there: 200, changed=false
	writeConflict              // based on another revision: 409 rev_conflict
)

// decideWrite: the same content is accepted whatever base_rev says (a repeat after a lost
// answer); other content only on the current revision.
func decideWrite(stored, sent []byte, rev, baseRev int64) write {
	switch {
	case string(stored) == string(sent):
		return writeSame
	case baseRev != rev:
		return writeConflict
	default:
		return writeNew
	}
}

// nextWaits is wait_since after storing snap (protocol "Answers and wait-me"): an item that
// stays wait-me with the same wait text keeps its value, any other wait-me item gets lastSeq.
func nextWaits(old map[string]wait, snap any, lastSeq int64) map[string]wait {
	out := map[string]wait{}
	obj, _ := snap.(map[string]any)
	items, _ := obj["items"].([]any)
	for _, it := range items {
		m, _ := it.(map[string]any)
		if m["status"] != "wait-me" {
			continue
		}
		id, _ := m["id"].(string)
		text, _ := m["wait"].(string) // absent, null and "" are the same question
		if o, ok := old[id]; ok && o.Wait == text {
			out[id] = o
		} else {
			out[id] = wait{Wait: text, Since: lastSeq}
		}
	}
	return out
}

func waitSince(waits map[string]wait) map[string]int64 {
	out := map[string]int64{}
	for id, w := range waits {
		out[id] = w.Since
	}
	return out
}

// syncedDue reports whether owner_synced_at (nil: never) should move to now.
func syncedDue(last *string, now time.Time) bool {
	if last == nil {
		return true
	}
	t := store.ParseStamp(*last)
	return t.IsZero() || now.Sub(t) >= syncedStep
}

func etag(rev int64) string { return `"` + strconv.FormatInt(rev, 10) + `"` }

func newGraphID() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 12)
	for i := 0; i < len(b); {
		var c [1]byte
		if _, err := rand.Read(c[:]); err != nil {
			panic(err)
		}
		if int(c[0]) < 256-256%len(alphabet) {
			b[i] = alphabet[int(c[0])%len(alphabet)]
			i++
		}
	}
	return string(b)
}
