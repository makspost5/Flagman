package graphs

// Pure rules of the history of items (protocol "GET .../items/{item}/history"): which items
// changed between two snapshots, and whether a change is the one a move asked for. Table
// tests in moves_test.go.

import "sort"

// Limits of the history of an item.
const (
	historyPage    = 200 // changes in one GET at most
	historyDefault = 50  // changes in one GET when limit is not given
)

// diff is an item whose status or stage differs between two snapshots; from is nil for an
// item that appeared, to for one that went.
type diff struct {
	item     string
	from, to *place
}

// itemChanges lists the items whose place differs from old to cur, by id.
func itemChanges(old, cur map[string]place) []diff {
	ids := make([]string, 0, len(old)+len(cur))
	for id := range old {
		ids = append(ids, id)
	}
	for id := range cur {
		if _, ok := old[id]; !ok {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	var out []diff
	for _, id := range ids {
		o, inOld := old[id]
		n, inCur := cur[id]
		if inOld && inCur && o == n {
			continue
		}
		d := diff{item: id}
		if inOld {
			d.from = &o
		}
		if inCur {
			d.to = &n
		}
		out = append(out, d)
	}
	return out
}

// moveOpen reports whether move m can still be taken by a change: no change took it, and
// its item has not changed on the hub since the snapshot it was checked against
// (lastChange is the rev of the item's newest change, 0 when it has none).
func moveOpen(m moveInfo, taken bool, lastChange int64) bool {
	return !taken && lastChange <= m.Rev
}

// movedBy reports whether d, stored as snapshot rev, is what open move m asked for;
// lastChange is the rev of the item's newest change before this one.
func movedBy(m moveInfo, d diff, rev, lastChange int64) bool {
	return d.from != nil && d.to != nil && *d.from == m.From && *d.to == m.To && m.Rev < rev &&
		moveOpen(m, false, lastChange)
}

// staleMoveOK reports whether a move based on an older snapshot (then) may still be taken
// against the current one (now): the stages are the same (sameStages), so a stage number
// names the stage it named then, and the item is in both, as it was, and has not changed on
// the hub since (changedSince). Then its from is what the person saw.
func staleMoveOK(then, now map[string]place, item string, sameStages, changedSince bool) bool {
	a, inThen := then[item]
	b, inNow := now[item]
	return sameStages && inThen && inNow && a == b && !changedSince
}

// historyLimit reads limit of GET history; given says whether it was in the query.
func historyLimit(limit string, given bool) (int, bool) {
	if !given {
		return historyDefault, true
	}
	n, ok := atLeast(limit)
	if !ok || n < 1 {
		return 0, false
	}
	return int(min(n, historyPage)), true
}
