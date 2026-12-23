package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/makspost5/Flagman/hub/internal/store"
)

// Role is what a person may do on the hub.
type Role string

const (
	// Member is every signed-in person: reads all graphs, comments, answers, publishes own graphs.
	Member Role = "member"
	// Admin may also hide entries, delete and hand over graphs, revoke tokens and read the audit.
	Admin Role = "admin"
)

// User is a person known to the hub.
type User struct {
	ID    string
	Login string
	Name  string // may be empty
	Role  Role
}

// Where a person signed in, for users.issuer.
const (
	issuerProxy  = "proxy"
	issuerLocal  = LocalIssuer
	subjectAdmin = "admin"
)

// identity is what a sign-in says about a person.
type identity struct {
	Issuer, Subject string
	Login           string // wanted login, before it is made unique
	Name            string
	Role            Role
	Facts           *facts // stored in users.facts; nil for the emergency admin
}

// users stores people and web sessions.
type users struct {
	db    *sql.DB
	now   func() time.Time
	audit *store.Audit
}

// upsert finds the person by issuer and subject or adds them. Name and role are updated;
// the login stays as it was first given.
func (u *users) upsert(ctx context.Context, id identity) (user User, err error) {
	now := store.Stamp(u.now())
	var roleChange *store.AuditRecord
	err = store.InTx(ctx, u.db, func(tx *sql.Tx) error {
		var name sql.NullString
		err := tx.QueryRowContext(ctx, "SELECT id, login, name, role FROM users WHERE issuer = ? AND subject = ?",
			id.Issuer, id.Subject).Scan(&user.ID, &user.Login, &name, &user.Role)
		switch {
		case err == nil:
			if user.Role != id.Role {
				roleChange = &store.AuditRecord{Event: "role_changed", Attrs: []any{"user", user.ID,
					"login", user.Login, "from", string(user.Role), "to", string(id.Role)}}
				if err := u.audit.Add(ctx, tx, *roleChange); err != nil {
					return err
				}
			}
			_, err = tx.ExecContext(ctx, "UPDATE users SET name = ?, role = ?, facts = ?, last_seen_at = ? WHERE id = ?",
				nullable(id.Name), string(id.Role), factsJSON(id.Facts), now, user.ID)
			return err
		case errors.Is(err, sql.ErrNoRows):
			user.ID = "u_" + randomID(10)
			if user.Login, err = freeLogin(ctx, tx, id.Login); err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO users (id, issuer, subject, login, name, role, facts, created_at, last_seen_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, user.ID, id.Issuer, id.Subject, user.Login, nullable(id.Name),
				string(id.Role), factsJSON(id.Facts), now, now)
			return err
		default:
			return err
		}
	})
	if err != nil {
		return User{}, err
	}
	if roleChange != nil {
		u.audit.Emit(*roleChange)
	}
	user.Name, user.Role = id.Name, id.Role
	return user, nil
}

func factsJSON(f *facts) any {
	if f == nil {
		return nil
	}
	b, err := json.Marshal(f)
	if err != nil {
		return nil // a struct of strings always encodes
	}
	return string(b)
}

// ended is what endSignIns removed.
type ended struct {
	Sessions, Tokens int64
}

func (e ended) any() bool { return e.Sessions > 0 || e.Tokens > 0 }

// endSignIns ends every sign-in of a person: web sessions, fm's sign-ins (refresh tokens and,
// with them, their access tokens) and device codes they approved that fm has not collected.
func endSignIns(ctx context.Context, q store.Queryer, userID string) (ended, error) {
	var e ended
	res, err := q.ExecContext(ctx, "DELETE FROM web_sessions WHERE user_id = ?", userID)
	if err != nil {
		return ended{}, err
	}
	if e.Sessions, err = res.RowsAffected(); err != nil {
		return ended{}, err
	}
	if res, err = q.ExecContext(ctx, "DELETE FROM refresh_tokens WHERE user_id = ?", userID); err != nil {
		return ended{}, err
	}
	if e.Tokens, err = res.RowsAffected(); err != nil {
		return ended{}, err
	}
	_, err = q.ExecContext(ctx, "DELETE FROM device_codes WHERE user_id = ?", userID)
	return e, err
}

// refuse ends the sign-ins of a person the allowlist keeps out, if the hub knows them. It
// adds nobody: a person refused at their first sign-in leaves no row behind.
func (u *users) refuse(ctx context.Context, issuer, subject string) (user User, e ended, err error) {
	err = store.InTx(ctx, u.db, func(tx *sql.Tx) error {
		var name sql.NullString
		err := tx.QueryRowContext(ctx, "SELECT id, login, name, role FROM users WHERE issuer = ? AND subject = ?",
			issuer, subject).Scan(&user.ID, &user.Login, &name, &user.Role)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		user.Name = name.String
		e, err = endSignIns(ctx, tx, user.ID)
		return err
	})
	if err != nil {
		return User{}, ended{}, err
	}
	return user, e, nil
}

// startCheck decides again, at start, for the settings of this start, from the facts of each
// person's last sign-in. It sets their role from FLAGMAN_HUB_ADMINS and
// FLAGMAN_HUB_ADMIN_GROUPS, so an admin removed from them is a member from this start (a person
// without stored facts keeps their role until their next sign-in). When the
// allowlist is on it ends every sign-in of the people it keeps out; a person without stored
// facts (last signed in before the hub stored them) is kept out too: they sign in again, and
// then the hub knows. The emergency admin is not affected. It returns how many people's
// sign-ins it ended, how many admins there are after it, and the admin entries that match
// only user names (access.nameOnlyAdmins).
func (u *users) startCheck(ctx context.Context, a access) (res startResult, err error) {
	var records []store.AuditRecord
	err = store.InTx(ctx, u.db, func(tx *sql.Tx) error {
		records, res = nil, startResult{}
		var knownFacts []facts
		rows, err := tx.QueryContext(ctx, "SELECT id, issuer, login, role, facts FROM users WHERE issuer <> ? ORDER BY id",
			issuerLocal)
		if err != nil {
			return err
		}
		type person struct {
			id, issuer, login string
			role              Role
			facts             sql.NullString
		}
		var out []person
		for rows.Next() {
			var p person
			if err := rows.Scan(&p.id, &p.issuer, &p.login, &p.role, &p.facts); err != nil {
				rows.Close()
				return err
			}
			out = append(out, p)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, p := range out {
			var f facts
			known := p.facts.Valid && json.Unmarshal([]byte(p.facts.String), &f) == nil
			role := p.role
			if known {
				knownFacts = append(knownFacts, f)
				role = a.role(f)
				if role != p.role {
					r := store.AuditRecord{Event: "role_changed", Attrs: []any{"user", p.id, "login", p.login,
						"from", string(p.role), "to", string(role)}}
					if _, err := tx.ExecContext(ctx, "UPDATE users SET role = ? WHERE id = ?", string(role), p.id); err != nil {
						return err
					}
					if err := u.audit.Add(ctx, tx, r); err != nil {
						return err
					}
					records = append(records, r)
				}
			}
			if role == Admin {
				res.Admins++
			}
			if !a.listOn() || (known && a.allowed(p.issuer, f)) {
				continue
			}
			reason := "not_listed"
			if !known {
				reason = "unknown"
			}
			e, err := endSignIns(ctx, tx, p.id)
			if err != nil {
				return err
			}
			if !e.any() {
				continue
			}
			r := store.AuditRecord{Event: "access_removed", Attrs: []any{"user", p.id, "login", p.login,
				"reason", reason, "sessions", e.Sessions, "tokens", e.Tokens}}
			if err := u.audit.Add(ctx, tx, r); err != nil {
				return err
			}
			records = append(records, r)
			res.Ended++
		}
		res.NameOnlyAdmins = a.nameOnlyAdmins(knownFacts)
		return nil
	})
	if err != nil {
		return startResult{}, err
	}
	for _, r := range records {
		u.audit.Emit(r)
	}
	return res, nil
}

// startResult is what startCheck found.
type startResult struct {
	Ended          int      // people whose sign-ins it ended
	Admins         int      // people with the admin role after it, the emergency admin aside
	NameOnlyAdmins []string // FLAGMAN_HUB_ADMINS entries that match only user names
}

// freeLogin returns want, or want2, want3... whichever is not taken. The transaction holds
// the write lock (_txlock=immediate), so nobody takes it in between.
func freeLogin(ctx context.Context, tx *sql.Tx, want string) (string, error) {
	for n := 1; n < 10000; n++ {
		login := want
		if n > 1 {
			suffix := strconv.Itoa(n)
			login = strings.TrimRight(clipRunes(want, maxLogin-len(suffix)), "._-") + suffix
		}
		var one int
		err := tx.QueryRowContext(ctx, "SELECT 1 FROM users WHERE login = ?", login).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return login, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("no free login for %q", want)
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// newSession stores a session for the user and returns the cookie value.
func (u *users) newSession(ctx context.Context, userID string, ttl time.Duration) (string, error) {
	token := randomToken()
	now := u.now()
	// Sessions are few; dropping the expired ones here keeps the table small without a timer.
	if _, err := u.db.ExecContext(ctx, "DELETE FROM web_sessions WHERE expires_at <= ?", store.Stamp(now)); err != nil {
		return "", err
	}
	_, err := u.db.ExecContext(ctx,
		"INSERT INTO web_sessions (token_hash, user_id, created_at, expires_at) VALUES (?, ?, ?, ?)",
		hashToken(token), userID, store.Stamp(now), store.Stamp(now.Add(ttl)))
	return token, err
}

// session returns the user of a live session, the issuer the person signed in with, and when
// the session ends.
func (u *users) session(ctx context.Context, token string) (User, string, time.Time, bool, error) {
	var user User
	var name sql.NullString
	var issuer, expires string
	err := u.db.QueryRowContext(ctx, `SELECT u.id, u.login, u.name, u.role, u.issuer, s.expires_at
		FROM web_sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ? AND s.expires_at > ?`, hashToken(token), store.Stamp(u.now())).
		Scan(&user.ID, &user.Login, &name, &user.Role, &issuer, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, "", time.Time{}, false, nil
	}
	if err != nil {
		return User{}, "", time.Time{}, false, err
	}
	user.Name = name.String
	return user, issuer, store.ParseStamp(expires), true, nil
}

// extendSession lets a session that is still there live for ttl from now.
func (u *users) extendSession(ctx context.Context, token string, ttl time.Duration) error {
	_, err := u.db.ExecContext(ctx, "UPDATE web_sessions SET expires_at = ? WHERE token_hash = ?",
		store.Stamp(u.now().Add(ttl)), hashToken(token))
	return err
}

func (u *users) endSession(ctx context.Context, token string) error {
	_, err := u.db.ExecContext(ctx, "DELETE FROM web_sessions WHERE token_hash = ?", hashToken(token))
	return err
}

// endLocalSessions ends the sessions of the emergency admin. The hub calls it at start when
// the emergency password is not set, so switching the admin off also signs it out.
func (u *users) endLocalSessions(ctx context.Context) (int64, error) {
	res, err := u.db.ExecContext(ctx, `DELETE FROM web_sessions
		WHERE user_id IN (SELECT id FROM users WHERE issuer = ?)`, issuerLocal)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// randomToken is 256 bits from the system's secure source, base64url.
func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand does not fail on supported systems
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

const idAlphabet = "abcdefghijklmnopqrstuvwxyz0123456789"

func randomID(n int) string { return randomFrom(idAlphabet, n) }

func randomFrom(alphabet string, n int) string {
	b := make([]byte, n)
	max := 256 - 256%len(alphabet) // reject bytes that would bias the result
	for i := 0; i < n; {
		var c [1]byte
		if _, err := rand.Read(c[:]); err != nil {
			panic(err)
		}
		if int(c[0]) < max {
			b[i] = alphabet[int(c[0])%len(alphabet)]
			i++
		}
	}
	return string(b)
}

const (
	maxLogin = 32
	maxName  = 200
)

// makeLogin turns an IdP user name or e-mail into a login: lower case letters, digits and
// . _ -, starting with a letter or digit, at most maxLogin characters.
func makeLogin(username, email string) string {
	src := username
	if src == "" {
		src, _, _ = strings.Cut(email, "@")
	}
	if at := strings.IndexByte(src, '@'); at > 0 {
		src = src[:at] // a user name that is an e-mail address
	}
	var b strings.Builder
	for _, r := range strings.ToLower(src) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '.' || r == '_' || r == '-':
			if b.Len() > 0 {
				b.WriteRune(r)
			}
		}
		if b.Len() >= maxLogin {
			break
		}
	}
	login := strings.TrimRight(b.String(), "._-")
	if login == "" {
		return "user"
	}
	return login
}

// cleanName drops control and bidirectional formatting characters and cuts the name.
func cleanName(s string) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
	return clipRunes(strings.Join(strings.Fields(s), " "), maxName)
}

func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// isLocal reports whether the person is the emergency admin, who cannot sign fm in: its
// sessions end when the hub restarts, and a token would outlive them.
func (u *users) isLocal(ctx context.Context, userID string) (bool, error) {
	var issuer string
	err := u.db.QueryRowContext(ctx, "SELECT issuer FROM users WHERE id = ?", userID).Scan(&issuer)
	return issuer == issuerLocal, err
}
