package graphs

// Who listens to the live stream of which graph (protocol "Live updates (SSE)"), how many
// streams each person has open, and the wake-up after a change. A wake-up carries nothing:
// the stream reads what changed from the database (stream_service.go), so it never misses an
// entry or sends entries out of order, however commits and wake-ups interleave.

import (
	"errors"
	"sync"
)

// Errors of opening a stream.
var (
	ErrTooManyStreams = errors.New("this person has too many open streams")
	ErrStopping       = errors.New("the hub is stopping")
)

type broker struct {
	mu      sync.Mutex
	max     int // open streams per person
	graphs  map[string]map[*listener]struct{}
	perUser map[string]int
	stopped bool
}

// listener is one open stream.
type listener struct {
	graph, user string
	wake        chan struct{} // holds one wake-up: wake-ups that come meanwhile merge into it
	subgraph    chan struct{} // the same, for a change in one of the graph's subgraphs
	stop        chan struct{} // closed when the hub stops
}

func newBroker(max int) *broker {
	return &broker{max: max, graphs: map[string]map[*listener]struct{}{}, perUser: map[string]int{}}
}

// join opens a stream of graph for user.
func (b *broker) join(graph, user string) (*listener, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case b.stopped:
		return nil, ErrStopping
	case b.perUser[user] >= b.max:
		return nil, ErrTooManyStreams
	}
	l := &listener{graph: graph, user: user, wake: make(chan struct{}, 1), subgraph: make(chan struct{}, 1), stop: make(chan struct{})}
	if b.graphs[graph] == nil {
		b.graphs[graph] = map[*listener]struct{}{}
	}
	b.graphs[graph][l] = struct{}{}
	b.perUser[user]++
	return l, nil
}

// leave closes a stream opened by join.
func (b *broker) leave(l *listener) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.graphs[l.graph][l]; !ok {
		return
	}
	delete(b.graphs[l.graph], l)
	if len(b.graphs[l.graph]) == 0 {
		delete(b.graphs, l.graph)
	}
	if b.perUser[l.user]--; b.perUser[l.user] <= 0 {
		delete(b.perUser, l.user)
	}
}

// notify wakes the streams of graph: something of it changed and is committed.
func (b *broker) notify(graph string) {
	b.wakeAll(graph, func(l *listener) chan struct{} { return l.wake })
}

// notifySubgraph wakes the streams of graph with the other wake-up: the snapshot of a graph
// below it changed. Nothing of graph itself is read again; the stream only tells its client,
// which reads the subgraph summaries again.
func (b *broker) notifySubgraph(graph string) {
	b.wakeAll(graph, func(l *listener) chan struct{} { return l.subgraph })
}

func (b *broker) wakeAll(graph string, ch func(*listener) chan struct{}) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for l := range b.graphs[graph] {
		select {
		case ch(l) <- struct{}{}:
		default: // a wake-up is already waiting
		}
	}
}

// stop ends every stream and refuses new ones: the hub is shutting down, and the server
// waits for open responses to end.
func (b *broker) stop() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopped {
		return
	}
	b.stopped = true
	for _, ls := range b.graphs {
		for l := range ls {
			close(l.stop)
		}
	}
}

// open is the number of open streams, for tests.
func (b *broker) open() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, ls := range b.graphs {
		n += len(ls)
	}
	return n
}
