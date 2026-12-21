package auth

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/makspost5/Flagman/hub/internal/store"
)

// Lifetimes and limits of fm's sign-in (docs/hub/protocol.md, "Device flow" and "Refresh").
const (
	DeviceCodeTTL   = 10 * time.Minute
	DeviceInterval  = 5 * time.Second
	AccessTokenTTL  = time.Hour
	RefreshTokenTTL = 90 * 24 * time.Hour
	RefreshIdleTTL  = 30 * 24 * time.Hour
	// RefreshReuseGrace: a replaced refresh token that comes back this soon is a second fm
	// that read it before the first saved the new one: invalid_grant, the sign-in lives on.
	// Later it means a copy of the sign-in is in other hands, and the hub ends the sign-in.
	RefreshReuseGrace = time.Minute
	// keepReplaced: how many replaced refresh tokens of a sign-in are kept to catch a copy.
	// An older copy is only refused; the cap keeps a client that refreshes in a loop from
	// filling the database.
	keepReplaced = 50

	slowDownStep    = 5 * time.Second
	pollTolerance   = time.Second // a poll this much early is still in time (network jitter)
	keepExpired     = time.Hour   // expired device codes still answer expired_token this long
	maxPendingCode  = 1000        // device codes waiting at once, from everyone
	userCodeLetters = "BCDFGHJKLMNPQRSTVWXZ"
	userCodeLen     = 8
	maxClientLen    = 200

	prefixAccess  = "fmh_at_"
	prefixRefresh = "fmh_rt_"
	prefixDevice  = "fmh_dc_"
)

// errTooManyCodes: too many device sign-ins are waiting; someone is filling the table.
var errTooManyCodes = errors.New("too many device codes are waiting")

// tokens stores device codes and fm's tokens. Only hashes of codes and tokens are stored.
type tokens struct {
	db  *sql.DB
	now func() time.Time
}

// deviceCode is a device sign-in in progress, as the /device page shows it.
type deviceCode struct {
	UserCode   string // without the dash
	Client     string
	ClientAddr string
	CreatedAt  time.Time
	ExpiresAt  time.Time
}

// newDevice starts a device sign-in and returns the device code and the user code.
func (t *tokens) newDevice(ctx context.Context, addr, client string) (device, user string, err error) {
	now := t.now()
	err = store.InTx(ctx, t.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM device_codes WHERE expires_at <= ?",
			store.Stamp(now.Add(-keepExpired))); err != nil {
			return err
		}
		var waiting int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM device_codes WHERE state = 'pending' AND expires_at > ?",
			store.Stamp(now)).Scan(&waiting); err != nil {
			return err
		}
		if waiting >= maxPendingCode {
			return errTooManyCodes
		}
		device = prefixDevice + randomToken()
		for try := 0; ; try++ {
			user = randomFrom(userCodeLetters, userCodeLen)
			var one int
			err := tx.QueryRowContext(ctx, "SELECT 1 FROM device_codes WHERE user_code = ?", user).Scan(&one)
			if err == nil {
				if try < 10 {
					continue // taken; 20^8 codes make this rare
				}
				return errors.New("no free user code")
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO device_codes
				(code_hash, user_code, state, client, client_addr, interval_s, created_at, expires_at)
				VALUES (?, ?, 'pending', ?, ?, ?, ?, ?)`,
				hashToken(device), user, nullable(cleanClient(client)), addr, int(DeviceInterval/time.Second),
				store.Stamp(now), store.Stamp(now.Add(DeviceCodeTTL)))
			return err
		}
	})
	if err != nil {
		return "", "", err
	}
	return device, user, nil
}

// pendingDevice finds a device sign-in that waits for its person.
func (t *tokens) pendingDevice(ctx context.Context, userCode string) (deviceCode, bool, error) {
	var d deviceCode
	var client sql.NullString
	var created, expires string
	err := t.db.QueryRowContext(ctx, `SELECT user_code, client, client_addr, created_at, expires_at
		FROM device_codes WHERE user_code = ? AND state = 'pending' AND expires_at > ?`,
		userCode, store.Stamp(t.now())).Scan(&d.UserCode, &client, &d.ClientAddr, &created, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return deviceCode{}, false, nil
	}
	if err != nil {
		return deviceCode{}, false, err
	}
	d.Client = client.String
	d.CreatedAt = store.ParseStamp(created)
	d.ExpiresAt = store.ParseStamp(expires)
	return d, true, nil
}

// decideDevice approves (for userID) or declines a waiting device sign-in. false: there was
// no such sign-in waiting (used, declined, expired or never there).
func (t *tokens) decideDevice(ctx context.Context, userCode, userID string, approve bool) (bool, error) {
	state, user := "denied", any(nil)
	if approve {
		state, user = "approved", userID
	}
	res, err := t.db.ExecContext(ctx, `UPDATE device_codes SET state = ?, user_id = ?
		WHERE user_code = ? AND state = 'pending' AND expires_at > ?`, state, user, userCode, store.Stamp(t.now()))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// tokenGrant is what the token endpoint answers on success.
type tokenGrant struct {
	Access    string
	Refresh   string // a new one on every refresh too (rotation)
	RefreshID string
	User      User
}

// pollResult is a device code's answer while it is not a grant: one of the protocol codes.
type pollResult string

const (
	pollPending  pollResult = "authorization_pending"
	pollSlowDown pollResult = "slow_down"
	pollDenied   pollResult = "access_denied"
	pollExpired  pollResult = "expired_token"
	pollInvalid  pollResult = "invalid_grant"
)

// poll answers a client polling with its device code. On approval it issues the tokens and
// marks the code used in the same transaction, so a code gives tokens once.
func (t *tokens) poll(ctx context.Context, device string) (g tokenGrant, res pollResult, err error) {
	if !strings.HasPrefix(device, prefixDevice) {
		return tokenGrant{}, pollInvalid, nil
	}
	// Look first without a transaction: transactions take the write lock at once
	// (_txlock=immediate), and anyone may send made-up codes.
	if ok, err := t.exists(ctx, "SELECT 1 FROM device_codes WHERE code_hash = ?", device); err != nil || !ok {
		if err != nil {
			return tokenGrant{}, "", err
		}
		return tokenGrant{}, pollInvalid, nil
	}
	now := t.now()
	err = store.InTx(ctx, t.db, func(tx *sql.Tx) error {
		g, res, err = t.pollTx(ctx, tx, device, now)
		return err
	})
	if errors.Is(err, errUserGone) {
		return tokenGrant{}, pollInvalid, nil
	}
	if err != nil {
		return tokenGrant{}, "", err
	}
	return g, res, nil
}

// errUserGone: the person who approved a device code no longer exists.
var errUserGone = errors.New("user gone")

// pollTx is poll inside its transaction.
func (t *tokens) pollTx(ctx context.Context, tx *sql.Tx, device string, now time.Time) (tokenGrant, pollResult, error) {
	var state, expires, created, addr string
	var userID, lastPoll, client sql.NullString
	var interval int
	err := tx.QueryRowContext(ctx, `SELECT state, user_id, interval_s, created_at, expires_at, last_poll_at,
		client, client_addr FROM device_codes WHERE code_hash = ?`, hashToken(device)).
		Scan(&state, &userID, &interval, &created, &expires, &lastPoll, &client, &addr)
	if errors.Is(err, sql.ErrNoRows) {
		return tokenGrant{}, pollInvalid, nil
	}
	if err != nil {
		return tokenGrant{}, "", err
	}
	if state == "used" {
		return tokenGrant{}, pollInvalid, nil
	}
	if store.Stamp(now) >= expires {
		return tokenGrant{}, pollExpired, nil
	}
	if lastPoll.Valid {
		last := store.ParseStamp(lastPoll.String)
		if now.Sub(last) < time.Duration(interval)*time.Second-pollTolerance {
			// RFC 8628 3.5: the client adds 5 seconds for the rest of the flow; so does the hub.
			_, err := tx.ExecContext(ctx, "UPDATE device_codes SET interval_s = interval_s + ?, last_poll_at = ? WHERE code_hash = ?",
				int(slowDownStep/time.Second), store.Stamp(now), hashToken(device))
			return tokenGrant{}, pollSlowDown, err
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE device_codes SET last_poll_at = ? WHERE code_hash = ?",
		store.Stamp(now), hashToken(device)); err != nil {
		return tokenGrant{}, "", err
	}
	switch state {
	case "pending":
		return tokenGrant{}, pollPending, nil
	case "denied":
		return tokenGrant{}, pollDenied, nil
	}
	// approved
	user, ok, err := userByID(ctx, tx, userID.String)
	if err != nil {
		return tokenGrant{}, "", err
	}
	if !ok {
		return tokenGrant{}, "", errUserGone // rolls back last_poll_at too
	}
	if _, err := tx.ExecContext(ctx, "UPDATE device_codes SET state = 'used' WHERE code_hash = ?", hashToken(device)); err != nil {
		return tokenGrant{}, "", err
	}
	g, err := t.grant(ctx, tx, user, client, addr, now)
	return g, "", err
}

// grant stores a new sign-in of fm for user: a refresh token with its first access token.
func (t *tokens) grant(ctx context.Context, tx *sql.Tx, user User, client, addr any, now time.Time) (tokenGrant, error) {
	g := tokenGrant{Refresh: prefixRefresh + randomToken(), RefreshID: "t_" + randomID(12), User: user}
	if err := t.sweep(ctx, tx, now); err != nil {
		return tokenGrant{}, err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO refresh_tokens
		(id, token_hash, user_id, client, client_addr, created_at, last_used_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, g.RefreshID, hashToken(g.Refresh), user.ID, client, addr,
		store.Stamp(now), store.Stamp(now), store.Stamp(now.Add(RefreshTokenTTL)))
	if err != nil {
		return tokenGrant{}, err
	}
	if g.Access, err = t.newAccess(ctx, tx, g.RefreshID, now); err != nil {
		return tokenGrant{}, err
	}
	return g, nil
}

// issue signs fm in for userID without the device flow (the local owner, local.go).
func (t *tokens) issue(ctx context.Context, userID, client, addr string) (g tokenGrant, err error) {
	err = store.InTx(ctx, t.db, func(tx *sql.Tx) error {
		user, ok, err := userByID(ctx, tx, userID)
		if err != nil {
			return err
		}
		if !ok {
			return errUserGone
		}
		g, err = t.grant(ctx, tx, user, nullable(client), addr, t.now())
		return err
	})
	return g, err
}

// refreshResult is what a refresh token got.
type refreshResult int

const (
	refreshOK      refreshResult = iota
	refreshInvalid               // unknown, revoked, expired, idle too long or replaced just now
	refreshReused                // replaced a while ago: the sign-in is ended (g.RefreshID, g.User.ID)
)

// refresh gives a new access token and a new refresh token for a live refresh token; the old
// refresh token stops working.
func (t *tokens) refresh(ctx context.Context, refresh string) (g tokenGrant, res refreshResult, err error) {
	if !strings.HasPrefix(refresh, prefixRefresh) {
		return tokenGrant{}, refreshInvalid, nil
	}
	if ok, err := t.exists(ctx, `SELECT 1 FROM refresh_tokens WHERE token_hash = ?1
		UNION ALL SELECT 1 FROM refresh_used WHERE token_hash = ?1`, refresh); err != nil || !ok {
		return tokenGrant{}, refreshInvalid, err
	}
	now := t.now()
	old := hashToken(refresh)
	res = refreshInvalid
	err = store.InTx(ctx, t.db, func(tx *sql.Tx) error {
		var userID string
		err := tx.QueryRowContext(ctx, `SELECT r.id, r.user_id FROM refresh_tokens r JOIN users u ON u.id = r.user_id
			WHERE r.token_hash = ? AND r.expires_at > ? AND r.last_used_at > ? AND u.issuer <> ?`,
			old, store.Stamp(now), store.Stamp(now.Add(-RefreshIdleTTL)), issuerLocal).
			Scan(&g.RefreshID, &userID)
		if errors.Is(err, sql.ErrNoRows) {
			res, err = t.replaced(ctx, tx, old, now, &g)
			return err
		}
		if err != nil {
			return err
		}
		var ok bool
		if g.User, ok, err = userByID(ctx, tx, userID); err != nil || !ok {
			return err
		}
		g.Refresh = prefixRefresh + randomToken()
		if _, err := tx.ExecContext(ctx, "UPDATE refresh_tokens SET token_hash = ?, last_used_at = ? WHERE id = ?",
			hashToken(g.Refresh), store.Stamp(now), g.RefreshID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO refresh_used (token_hash, refresh_id, used_at) VALUES (?, ?, ?)",
			old, g.RefreshID, store.Stamp(now)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM refresh_used WHERE refresh_id = ?1 AND token_hash NOT IN
			(SELECT token_hash FROM refresh_used WHERE refresh_id = ?1 ORDER BY used_at DESC, rowid DESC LIMIT ?2)`,
			g.RefreshID, keepReplaced); err != nil {
			return err
		}
		if err := t.sweep(ctx, tx, now); err != nil {
			return err
		}
		if g.Access, err = t.newAccess(ctx, tx, g.RefreshID, now); err != nil {
			return err
		}
		res = refreshOK
		return nil
	})
	if err != nil || res == refreshInvalid {
		return tokenGrant{}, refreshInvalid, err
	}
	return g, res, nil
}

// replaced handles a refresh token the sign-in had before (hash old): within RefreshReuseGrace
// of its refresh it is only refused; later the sign-in is ended.
func (t *tokens) replaced(ctx context.Context, tx *sql.Tx, old []byte, now time.Time, g *tokenGrant) (refreshResult, error) {
	var recent bool
	err := tx.QueryRowContext(ctx, `SELECT u.refresh_id, r.user_id, u.used_at > ?
		FROM refresh_used u JOIN refresh_tokens r ON r.id = u.refresh_id
		WHERE u.token_hash = ? AND r.expires_at > ? AND r.last_used_at > ?`,
		store.Stamp(now.Add(-RefreshReuseGrace)), old, store.Stamp(now), store.Stamp(now.Add(-RefreshIdleTTL))).
		Scan(&g.RefreshID, &g.User.ID, &recent)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && recent) {
		return refreshInvalid, nil
	}
	if err != nil {
		return refreshInvalid, err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM refresh_tokens WHERE id = ?", g.RefreshID); err != nil {
		return refreshInvalid, err
	}
	return refreshReused, nil
}

// exists runs a lookup by the hash of secret outside any transaction.
func (t *tokens) exists(ctx context.Context, query, secret string) (bool, error) {
	var one int
	err := t.db.QueryRowContext(ctx, query, hashToken(secret)).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (t *tokens) newAccess(ctx context.Context, tx *sql.Tx, refreshID string, now time.Time) (string, error) {
	access := prefixAccess + randomToken()
	_, err := tx.ExecContext(ctx, "INSERT INTO access_tokens (token_hash, refresh_id, expires_at) VALUES (?, ?, ?)",
		hashToken(access), refreshID, store.Stamp(now.Add(AccessTokenTTL)))
	return access, err
}

// sweep drops expired tokens. Tokens are few; doing it when new ones are issued keeps the
// tables small without a timer.
func (t *tokens) sweep(ctx context.Context, tx *sql.Tx, now time.Time) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM access_tokens WHERE expires_at <= ?", store.Stamp(now)); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "DELETE FROM refresh_tokens WHERE expires_at <= ? OR last_used_at <= ?",
		store.Stamp(now), store.Stamp(now.Add(-RefreshIdleTTL)))
	return err
}

// accessUser is the bearer check: the person of a live access token.
func (t *tokens) accessUser(ctx context.Context, access string) (User, bool, error) {
	if !strings.HasPrefix(access, prefixAccess) {
		return User{}, false, nil
	}
	now := t.now()
	var user User
	var name sql.NullString
	err := t.db.QueryRowContext(ctx, `SELECT u.id, u.login, u.name, u.role
		FROM access_tokens a JOIN refresh_tokens r ON r.id = a.refresh_id JOIN users u ON u.id = r.user_id
		WHERE a.token_hash = ? AND a.expires_at > ? AND r.expires_at > ? AND r.last_used_at > ? AND u.issuer <> ?`,
		hashToken(access), store.Stamp(now), store.Stamp(now), store.Stamp(now.Add(-RefreshIdleTTL)), issuerLocal).
		Scan(&user.ID, &user.Login, &name, &user.Role)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, err
	}
	user.Name = name.String
	return user, true, nil
}

// revokeToken revokes the sign-in a refresh or access token belongs to: the refresh token
// and every access token issued from it. A refresh token the sign-in had before (rotation)
// revokes it too: fm hub logout may hold one while another fm rotates. It returns whose
// sign-in it was ("" when unknown).
func (t *tokens) revokeToken(ctx context.Context, token string) (string, error) {
	var query string
	switch {
	case strings.HasPrefix(token, prefixRefresh):
		query = `SELECT id, user_id FROM refresh_tokens WHERE token_hash = ?1
			UNION ALL SELECT r.id, r.user_id FROM refresh_used u JOIN refresh_tokens r ON r.id = u.refresh_id
			WHERE u.token_hash = ?1`
	case strings.HasPrefix(token, prefixAccess):
		query = `SELECT r.id, r.user_id FROM access_tokens a JOIN refresh_tokens r ON r.id = a.refresh_id
			WHERE a.token_hash = ?`
	default:
		return "", nil
	}
	var id, userID string
	err := t.db.QueryRowContext(ctx, query, hashToken(token)).Scan(&id, &userID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	_, err = t.db.ExecContext(ctx, "DELETE FROM refresh_tokens WHERE id = ?", id)
	return userID, err
}

// revokeID revokes one sign-in of a person, by the id the web shows. false: no such sign-in
// of this person.
func (t *tokens) revokeID(ctx context.Context, userID, id string) (bool, error) {
	res, err := t.db.ExecContext(ctx, "DELETE FROM refresh_tokens WHERE id = ? AND user_id = ?", id, userID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// revokeAll revokes every sign-in of a person and returns how many there were.
func (t *tokens) revokeAll(ctx context.Context, userID string) (int64, error) {
	res, err := t.db.ExecContext(ctx, "DELETE FROM refresh_tokens WHERE user_id = ?", userID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// tokenInfo is one sign-in of fm as the web lists it.
type tokenInfo struct {
	ID         string
	Client     string
	ClientAddr string
	CreatedAt  time.Time
	LastUsedAt time.Time
	ExpiresAt  time.Time // the earlier of the hard end and the idle end
}

// list returns the live sign-ins of a person, newest first.
func (t *tokens) list(ctx context.Context, userID string) ([]tokenInfo, error) {
	now := t.now()
	rows, err := t.db.QueryContext(ctx, `SELECT id, client, client_addr, created_at, last_used_at, expires_at
		FROM refresh_tokens WHERE user_id = ? AND expires_at > ? AND last_used_at > ?
		ORDER BY created_at DESC, id`, userID, store.Stamp(now), store.Stamp(now.Add(-RefreshIdleTTL)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []tokenInfo
	for rows.Next() {
		var ti tokenInfo
		var client sql.NullString
		var created, used, expires string
		if err := rows.Scan(&ti.ID, &client, &ti.ClientAddr, &created, &used, &expires); err != nil {
			return nil, err
		}
		ti.Client = client.String
		ti.CreatedAt = store.ParseStamp(created)
		ti.LastUsedAt = store.ParseStamp(used)
		ti.ExpiresAt = store.ParseStamp(expires)
		if idle := ti.LastUsedAt.Add(RefreshIdleTTL); idle.Before(ti.ExpiresAt) {
			ti.ExpiresAt = idle
		}
		out = append(out, ti)
	}
	return out, rows.Err()
}

// holder is a person with live sign-ins, for the admin's list: fm's and the web's.
type holder struct {
	User     User
	Tokens   int
	Sessions int
}

func (t *tokens) holders(ctx context.Context) ([]holder, error) {
	now := t.now()
	rows, err := t.db.QueryContext(ctx, `SELECT * FROM (SELECT u.id, u.login, u.name, u.role,
			(SELECT count(*) FROM refresh_tokens r WHERE r.user_id = u.id AND r.expires_at > ?1 AND r.last_used_at > ?2) AS tokens,
			(SELECT count(*) FROM web_sessions w WHERE w.user_id = u.id AND w.expires_at > ?1) AS sessions
		FROM users u) WHERE tokens > 0 OR sessions > 0 ORDER BY login`,
		store.Stamp(now), store.Stamp(now.Add(-RefreshIdleTTL)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []holder
	for rows.Next() {
		var h holder
		var name sql.NullString
		if err := rows.Scan(&h.User.ID, &h.User.Login, &name, &h.User.Role, &h.Tokens, &h.Sessions); err != nil {
			return nil, err
		}
		h.User.Name = name.String
		out = append(out, h)
	}
	return out, rows.Err()
}

func userByID(ctx context.Context, q store.Queryer, id string) (User, bool, error) {
	var user User
	var name sql.NullString
	err := q.QueryRowContext(ctx, "SELECT id, login, name, role FROM users WHERE id = ?", id).
		Scan(&user.ID, &user.Login, &name, &user.Role)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, err
	}
	user.Name = name.String
	return user, true, nil
}

// normalizeUserCode turns what a person typed into the stored form: upper case, no dash or
// spaces. "" when it cannot be a user code.
func normalizeUserCode(s string) string {
	if len(s) > 32 {
		return ""
	}
	s = strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(s)))
	if len(s) != userCodeLen {
		return ""
	}
	for _, r := range s {
		if !strings.ContainsRune(userCodeLetters, r) {
			return ""
		}
	}
	return s
}

// formatUserCode shows a stored user code as XXXX-XXXX.
func formatUserCode(s string) string {
	if len(s) != userCodeLen {
		return s
	}
	return s[:4] + "-" + s[4:]
}

// cleanClient keeps a User-Agent readable and short for the /device and tokens pages.
func cleanClient(s string) string {
	return clipRunes(cleanName(s), maxClientLen)
}

// limiter counts events by key in a sliding window: at most max per window. It forgets keys
// beyond maxKeys, so a flood of addresses cannot fill memory.
type limiter struct {
	mu      sync.Mutex
	max     int
	window  time.Duration
	maxKeys int
	events  map[string][]time.Time
}

func newLimiter(max int, window time.Duration) *limiter {
	return &limiter{max: max, window: window, maxKeys: 10000, events: map[string][]time.Time{}}
}

// allow records an event for key and reports whether it is within the limit.
func (l *limiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	recent := l.events[key][:0]
	for _, t := range l.events[key] {
		if now.Sub(t) < l.window {
			recent = append(recent, t)
		}
	}
	if len(recent) >= l.max {
		l.events[key] = recent
		return false
	}
	if _, ok := l.events[key]; !ok && len(l.events) >= l.maxKeys {
		for k, ts := range l.events {
			if len(ts) == 0 || now.Sub(ts[len(ts)-1]) >= l.window {
				delete(l.events, k)
			}
		}
		if len(l.events) >= l.maxKeys {
			return false // still full: refuse rather than forget someone's count
		}
	}
	l.events[key] = append(recent, now)
	return true
}
