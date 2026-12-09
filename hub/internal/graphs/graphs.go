// Package graphs is the owner's snapshot channel of the hub: publishing a graph, its
// metadata, and reading and replacing its snapshot (docs/hub/protocol.md, "Endpoints" and
// "Snapshots").
//
// The package follows hub/ARCHITECTURE.md: http.go turns requests into calls and errors into
// answers, service.go holds the rules that need the database and runs the transactions,
// store.go holds all the SQL, and rules.go and validate.go are pure functions.
package graphs

import (
	"database/sql"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"
)

// Limits of the snapshot channel.
const (
	SnapshotBody   = 1 << 20 // bytes of a POST or PUT with a snapshot
	KeepSnapshots  = 200     // snapshots kept per graph for the change feed
	idempotencyTTL = 7 * 24 * time.Hour
	syncedStep     = 30 * time.Second // owner_synced_at moves at most this often
)

// Config is what the snapshot channel needs from the hub settings.
type Config struct {
	BaseURL string // FLAGMAN_HUB_BASE_URL; empty: the URL a request came to
	Log     *slog.Logger
	Now     func() time.Time // nil = time.Now
}

// Service serves the graph endpoints.
type Service struct {
	db      *sql.DB
	log     *slog.Logger
	now     func() time.Time
	baseURL string
}

// New prepares the graph endpoints.
func New(db *sql.DB, cfg Config) *Service {
	s := &Service{db: db, log: cfg.Log, now: cfg.Now, baseURL: strings.TrimRight(cfg.BaseURL, "/")}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	if s.now == nil {
		s.now = time.Now
	}
	return s
}

// Errors of the snapshot channel; http.go turns them into protocol errors.
var (
	ErrNotFound  = errors.New("no such graph")
	ErrNotOwner  = errors.New("only the owner writes the snapshot")
	ErrNoDelete  = errors.New("only the owner, or an admin on the web, may delete the graph")
	ErrKeyReused = errors.New("this Idempotency-Key came with another request")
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
