// Package graphs is the hub's graphs: publishing a graph, its metadata, reading and replacing
// its snapshot, its journal of entries, the history of its items, exporting and deleting it
// (docs/hub/protocol.md, "Endpoints", "Snapshots", "Journal entries", "Moves from the web"
// and "Live updates (SSE)"). The journal is here
// and not in a package of its own because it lives in the graph's row: an entry moves
// last_seq in the same transaction, refers to items of the current snapshot, and goes with
// the graph when it is deleted or exported. The live stream (stream_*.go) is here for the
// same reason: its events are the graph's own changes, read from the graph's rows.
//
// The package follows hub/ARCHITECTURE.md: http.go turns requests into calls and errors into
// answers, service.go holds the rules that need the database and runs the transactions,
// store.go holds all the SQL, and rules.go and validate.go are pure functions. The journal's
// code is split the same way, in the journal_*.go files, and so are the history's
// (history_*.go) and the stream's.
package graphs

import (
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/makspost5/Flagman/hub/internal/auth"
	"github.com/makspost5/Flagman/hub/internal/metrics"
	"github.com/makspost5/Flagman/hub/internal/store"
)

// Limits of the snapshot channel.
const (
	SnapshotBody   = 1 << 20 // bytes of a POST or PUT with a snapshot
	KeepSnapshots  = 200     // snapshots kept per graph for the change feed
	idempotencyTTL = 7 * 24 * time.Hour
	syncedStep     = 30 * time.Second // owner_synced_at moves at most this often
)

// Config is what the graph endpoints need from the hub settings.
type Config struct {
	BaseURL string // FLAGMAN_HUB_BASE_URL; empty: the URL a request came to
	Log     *slog.Logger
	Now     func() time.Time // nil = time.Now

	// MaxStreams is how many live streams one person may have open; 0 = DefaultMaxStreams.
	MaxStreams int
	// Identify checks again who sent a request (auth.Service.Identify), so that a stream ends
	// when its credentials are revoked. nil: streams are not checked again.
	Identify func(*http.Request) (auth.Identity, error)
	// Metrics counts the open streams; nil counts nothing.
	Metrics *metrics.Metrics
}

// Service serves the graph endpoints.
type Service struct {
	db      *sql.DB
	log     *slog.Logger
	audit   *store.Audit
	now     func() time.Time
	baseURL string

	streams         *broker
	metrics         *metrics.Metrics
	identify        func(*http.Request) (auth.Identity, error)
	pingEvery       time.Duration // the stream's pace; tests shorten it
	recheckEvery    time.Duration
	checkTimeout    time.Duration
	graphEvery      time.Duration
	writeTimeout    time.Duration
	proxyStreamLife time.Duration
}

// New prepares the graph endpoints.
func New(db *sql.DB, cfg Config) *Service {
	s := &Service{db: db, log: cfg.Log, now: cfg.Now, baseURL: strings.TrimRight(cfg.BaseURL, "/"),
		identify: cfg.Identify, metrics: cfg.Metrics, pingEvery: pingEvery, recheckEvery: recheckEvery, checkTimeout: checkTimeout, graphEvery: graphEvery,
		writeTimeout: writeTimeout, proxyStreamLife: proxyStreamLife}
	if cfg.MaxStreams <= 0 {
		cfg.MaxStreams = DefaultMaxStreams
	}
	s.streams = newBroker(cfg.MaxStreams)
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	if s.now == nil {
		s.now = time.Now
	}
	s.audit = store.NewAudit(db, s.log, s.now)
	return s
}

// Stop ends the open live streams and refuses new ones. The server calls it when it shuts
// down (http.Server.RegisterOnShutdown), since it waits for open responses to end.
func (s *Service) Stop() { s.streams.stop() }

// Errors of the graph endpoints; http.go turns them into protocol errors. A *Problem is a
// request that refers to something the graph does not have.
var (
	ErrNotFound      = errors.New("no such graph")
	ErrNotOwner      = errors.New("only the owner writes the snapshot")
	ErrNoArchive     = errors.New("only the owner, or an admin on the web, may archive or restore the graph")
	ErrNoDelete      = errors.New("only the owner, or an admin on the web, may delete the graph")
	ErrNoHandOver    = errors.New("only an admin on the web may hand a graph to someone else")
	ErrUnknownLogin  = errors.New("nobody with this login has signed in to the hub")
	ErrLocalOwner    = errors.New("the emergency admin cannot own a graph: it cannot sign fm in")
	ErrKeyReused     = errors.New("this Idempotency-Key came with another request")
	ErrNoEntry       = errors.New("no such entry")
	ErrAgentNotOwner = errors.New("only the owner of the graph writes entries with fm")
	ErrWrongChannel  = errors.New("this kind of entry is not written from here")
	ErrNoHide        = errors.New("only the author of the entry, or an admin on the web, may hide it")
	ErrHideRecord    = errors.New("a hide record cannot be hidden")
	ErrSubgraphMove  = errors.New("the status and stage of this item come from its subgraph")
)

// RevConflict is a PUT based on another revision than the one the hub holds.
type RevConflict struct {
	Rev     int64 // the hub's revision
	BaseRev int64 // the revision the request was based on
}

func (e *RevConflict) Error() string {
	return "the hub has snapshot rev " + strconv.FormatInt(e.Rev, 10) +
		"; this one was based on rev " + strconv.FormatInt(e.BaseRev, 10)
}

type userObject struct {
	ID    string  `json:"id"`
	Login string  `json:"login"`
	Name  *string `json:"name"`
}

type metadata struct {
	Archived      bool       `json:"archived,omitempty"`
	ID            string     `json:"id"`
	URL           string     `json:"url"`
	Owner         userObject `json:"owner"`
	CreatedAt     string     `json:"created_at"`
	Rev           int64      `json:"rev"`
	UpdatedAt     string     `json:"updated_at"`
	OwnerSyncedAt *string    `json:"owner_synced_at"`
	LastSeq       int64      `json:"last_seq"`
}

// wait is what the hub remembers of an item that waits for a person.
type wait struct {
	Wait  string `json:"wait"`
	Since int64  `json:"since"`
}

type graph struct {
	meta  metadata
	waits map[string]wait
}

// listEntry is one graph of GET /api/v1/graphs (#101).
type listEntry struct {
	metadata
	Key     *string   `json:"key"`
	Title   *string   `json:"title"`
	Mine    bool      `json:"mine"`
	Items   itemCount `json:"items"`
	Preview *preview  `json:"preview,omitempty"`
}

// itemCount is how far a graph is: its items, those done, and those waiting on a person.
type itemCount struct {
	Total   int `json:"total"`
	Done    int `json:"done"`
	Waiting int `json:"waiting"`
}

// subgraphInfo is one linked item of GET /api/v1/graphs/{id}/subgraphs. The details are there
// only when the subgraph is available: a nil embedded pointer adds no fields to the JSON.
type subgraphInfo struct {
	Item      string `json:"item"`
	Graph     string `json:"graph"`
	Available bool   `json:"available"`
	Cycle     bool   `json:"cycle"`
	*subgraphDetail
}

type subgraphDetail struct {
	Title     *string    `json:"title"`
	Key       *string    `json:"key"`
	Owner     userObject `json:"owner"`
	URL       string     `json:"url"`
	Rev       int64      `json:"rev"`
	UpdatedAt string     `json:"updated_at"`
	Items     itemCount  `json:"items"`
	Status    string     `json:"status"`
}

// parentInfo is one item of GET /api/v1/graphs/{id}/parents: an item of another graph that
// shows this graph's progress.
type parentInfo struct {
	Graph     string  `json:"graph"`
	Item      string  `json:"item"`
	Title     *string `json:"title"`
	ItemTitle string  `json:"item_title"`
	URL       string  `json:"url"`
	updatedAt string
}

type listOptions struct {
	preview, archived, hideDone bool
	offset, limit               int
	scope, query                string
}

type filterCounts struct {
	All     int `json:"all"`
	Mine    int `json:"mine"`
	Waiting int `json:"waiting"`
}

type graphList struct {
	Graphs []listEntry   `json:"graphs"`
	Counts *filterCounts `json:"counts,omitempty"`
	More   bool          `json:"more,omitempty"`
}
