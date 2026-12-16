package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// OIDCConfig is the hub's OpenID Connect client.
type OIDCConfig struct {
	Issuer       string
	ClientID     string
	ClientSecret string   // empty for a public client
	Scopes       []string // includes openid
	GroupsClaim  string
}

// provider talks to the identity provider: the Authorization Code flow with PKCE (RFC 7636)
// and the ID token check of OpenID Connect Core 3.1.3.7. The hub fetches the provider's
// metadata and keys when the first person signs in, not at start, so a hub whose identity
// provider is down still starts and serves the trusted proxy and the emergency admin.
type provider struct {
	cfg    OIDCConfig
	client *http.Client
	now    func() time.Time

	mu        sync.Mutex
	meta      *metadata
	metaAt    time.Time
	keys      []jwk
	keysAt    time.Time
	keysFresh bool // keys were fetched for the current metadata

	// The last failed fetch: for retryAfterFailure the hub answers from it (or from the
	// old copy) instead of asking a provider that is down again on every request.
	metaErr, keysErr     error
	metaErrAt, keysErrAt time.Time
}

type metadata struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
}

const (
	metadataTTL   = time.Hour
	keysTTL       = time.Hour
	keysMinReload = 30 * time.Second // an unknown kid reloads the keys at most this often
	maxIdPBody    = 1 << 20
	clockSkew     = 2 * time.Minute

	retryAfterFailure = 30 * time.Second
)

// errIdP is a failure to talk to the identity provider, as opposed to a token it refused.
type errIdP struct{ msg string }

func (e errIdP) Error() string { return e.msg }

func newProvider(cfg OIDCConfig, client *http.Client, now func() time.Time) *provider {
	return &provider{cfg: cfg, client: client, now: now}
}

func (p *provider) metadata(ctx context.Context) (*metadata, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.meta != nil && p.now().Sub(p.metaAt) < metadataTTL {
		return p.meta, nil
	}
	var m metadata
	wellKnown := strings.TrimSuffix(p.cfg.Issuer, "/") + "/.well-known/openid-configuration"
	if p.metaErr != nil && p.now().Sub(p.metaErrAt) < retryAfterFailure {
		return nil, p.metaErr
	}
	if err := p.getJSON(ctx, wellKnown, &m); err != nil {
		if p.meta != nil {
			// Keep using the old metadata while the provider is down; try again later,
			// not on every request.
			p.metaAt = p.now().Add(retryAfterFailure - metadataTTL)
			return p.meta, nil
		}
		p.metaErr, p.metaErrAt = err, p.now()
		return nil, err
	}
	if err := checkMetadata(m, p.cfg.Issuer); err != nil {
		// A misconfigured provider is not asked again on every request either.
		p.metaErr, p.metaErrAt = err, p.now()
		return nil, err
	}
	p.metaErr = nil
	p.meta, p.metaAt, p.keysFresh = &m, p.now(), false
	return p.meta, nil
}

// checkMetadata checks the provider's metadata against the configured issuer.
func checkMetadata(m metadata, issuer string) error {
	// OpenID Connect Discovery 4.3: the issuer in the metadata must be exactly the one
	// configured, or an attacker who controls the metadata could name another issuer.
	if m.Issuer != issuer {
		return errIdP{fmt.Sprintf("the identity provider calls itself %q, not %q; set FLAGMAN_HUB_OIDC_ISSUER "+
			"to the issuer exactly as the provider names it", clip(m.Issuer, 200), issuer)}
	}
	for name, v := range map[string]string{
		"authorization_endpoint": m.AuthorizationEndpoint,
		"token_endpoint":         m.TokenEndpoint,
		"jwks_uri":               m.JWKSURI,
	} {
		u, err := url.Parse(v)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return errIdP{"the identity provider's metadata has no valid " + name}
		}
		if u.Scheme == "http" && !strings.HasPrefix(issuer, "http://") {
			return errIdP{"the identity provider's " + name + " is not https"}
		}
	}
	return nil
}

// signingKeys returns the provider's keys. reload asks for a fresh copy (a token named a key
// the hub has not seen: the provider rotated its keys), at most once every keysMinReload.
func (p *provider) signingKeys(ctx context.Context, m *metadata, reload bool) ([]jwk, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	age := p.now().Sub(p.keysAt)
	if p.keysFresh && age < keysTTL && (!reload || age < keysMinReload) {
		return p.keys, nil
	}
	var set struct {
		Keys []jwk `json:"keys"`
	}
	if p.keysErr != nil && p.now().Sub(p.keysErrAt) < retryAfterFailure {
		if p.keysFresh {
			return p.keys, nil
		}
		return nil, p.keysErr
	}
	if err := p.getJSON(ctx, m.JWKSURI, &set); err != nil {
		p.keysErr, p.keysErrAt = err, p.now()
		if p.keysFresh {
			return p.keys, nil
		}
		return nil, err
	}
	p.keysErr = nil
	p.keys, p.keysAt, p.keysFresh = set.Keys, p.now(), true
	return p.keys, nil
}

func (p *provider) getJSON(ctx context.Context, u string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return errIdP{"bad identity provider URL"}
	}
	req.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return errIdP{"cannot reach the identity provider: " + clip(err.Error(), 300)}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxIdPBody))
	if err != nil {
		return errIdP{"the identity provider's answer was cut off"}
	}
	if resp.StatusCode != http.StatusOK {
		return errIdP{fmt.Sprintf("the identity provider answered %d to %s", resp.StatusCode, clip(u, 200))}
	}
	if err := json.Unmarshal(body, v); err != nil {
		return errIdP{"the identity provider's answer from " + clip(u, 200) + " is not valid JSON"}
	}
	return nil
}

// authURL is where the browser goes to sign in.
func (p *provider) authURL(m *metadata, redirectURI, state, nonce, verifier string) string {
	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", p.cfg.ClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("scope", strings.Join(p.cfg.Scopes, " "))
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", pkceChallenge(verifier))
	q.Set("code_challenge_method", "S256")
	sep := "?"
	if strings.Contains(m.AuthorizationEndpoint, "?") {
		sep = "&"
	}
	return m.AuthorizationEndpoint + sep + q.Encode()
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// claims are the parts of the ID token the hub uses.
type claims struct {
	Subject       string
	Username      string // preferred_username
	Email         string
	EmailVerified bool
	Name          string
	Groups        []string
	HD            string // Google's hosted domain: the account's Workspace domain
}

// facts decide the person's role and whether they may sign in. An e-mail counts only when
// the provider verified it: many let people type any address into their profile.
func (c claims) facts() facts {
	f := facts{Groups: c.Groups, HD: c.HD}
	if c.Username != "" {
		f.Names = append(f.Names, c.Username)
	}
	if c.EmailVerified {
		f.Email = c.Email
	}
	return f
}

// exchange trades the code for tokens and returns the checked claims of the ID token.
func (p *provider) exchange(ctx context.Context, code, redirectURI, verifier, nonce string) (claims, error) {
	m, err := p.metadata(ctx)
	if err != nil {
		return claims{}, err
	}
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", redirectURI)
	form.Set("code_verifier", verifier)
	if p.cfg.ClientSecret == "" {
		form.Set("client_id", p.cfg.ClientID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return claims{}, errIdP{"bad token endpoint"}
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if p.cfg.ClientSecret != "" {
		// RFC 6749 2.3.1: both parts are form-encoded before they go into Basic.
		req.SetBasicAuth(url.QueryEscape(p.cfg.ClientID), url.QueryEscape(p.cfg.ClientSecret))
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return claims{}, errIdP{"cannot reach the identity provider: " + clip(err.Error(), 300)}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxIdPBody))
	if err != nil {
		return claims{}, errIdP{"the identity provider's answer was cut off"}
	}
	var tr struct {
		IDToken string `json:"id_token"`
		Error   string `json:"error"`
	}
	_ = json.Unmarshal(body, &tr)
	if resp.StatusCode != http.StatusOK {
		if tr.Error != "" {
			return claims{}, errIdP{"the identity provider refused the code: " + clip(tr.Error, 100)}
		}
		return claims{}, errIdP{fmt.Sprintf("the identity provider's token endpoint answered %d", resp.StatusCode)}
	}
	if tr.IDToken == "" {
		return claims{}, errIdP{"the identity provider sent no ID token; is the openid scope allowed for this client?"}
	}
	return p.verify(ctx, m, tr.IDToken, nonce)
}

// verify checks the ID token: signature, issuer, audience, authorized party, times, nonce.
func (p *provider) verify(ctx context.Context, m *metadata, token, nonce string) (claims, error) {
	h, payload, sig, signed, err := parseJWT(token)
	if err != nil {
		return claims{}, err
	}
	keys, err := p.signingKeys(ctx, m, false)
	if err != nil {
		return claims{}, err
	}
	err = verifySignature(h, signed, sig, keys)
	if errors.Is(err, errNoKey) {
		if keys, err = p.signingKeys(ctx, m, true); err == nil {
			err = verifySignature(h, signed, sig, keys)
		}
	}
	if err != nil {
		return claims{}, err
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(payload, &raw); err != nil {
		return claims{}, errors.New("the ID token payload is not a JSON object")
	}
	var c struct {
		Iss      string          `json:"iss"`
		Sub      string          `json:"sub"`
		Aud      json.RawMessage `json:"aud"`
		Azp      string          `json:"azp"`
		Exp      *json.Number    `json:"exp"`
		Iat      *json.Number    `json:"iat"`
		Nonce    string          `json:"nonce"`
		Username string          `json:"preferred_username"`
		Email    string          `json:"email"`
		Name     string          `json:"name"`
		Verified json.RawMessage `json:"email_verified"`
		HD       json.RawMessage `json:"hd"`
	}
	dec := json.NewDecoder(strings.NewReader(string(payload)))
	dec.UseNumber()
	if err := dec.Decode(&c); err != nil {
		return claims{}, errors.New("the ID token has claims of the wrong type")
	}
	if c.Iss != p.cfg.Issuer {
		return claims{}, errors.New("the ID token comes from another issuer")
	}
	aud, err := audience(c.Aud)
	if err != nil || !contains(aud, p.cfg.ClientID) {
		return claims{}, errors.New("the ID token was issued for another client")
	}
	if (len(aud) > 1 || c.Azp != "") && c.Azp != p.cfg.ClientID {
		return claims{}, errors.New("the ID token was issued to another client (azp)")
	}
	now := p.now()
	exp, ok := unixTime(c.Exp)
	if !ok || !now.Before(exp.Add(clockSkew)) {
		return claims{}, errors.New("the ID token has expired; check the clocks of the hub and the identity provider")
	}
	if iat, ok := unixTime(c.Iat); !ok || iat.After(now.Add(clockSkew)) {
		return claims{}, errors.New("the ID token is issued in the future; check the clocks of the hub and the identity provider")
	}
	if c.Nonce == "" || c.Nonce != nonce {
		return claims{}, errors.New("the ID token does not belong to this sign-in (nonce)")
	}
	if c.Sub == "" || len(c.Sub) > 255 {
		return claims{}, errors.New("the ID token has no valid subject")
	}
	return claims{
		Subject:       c.Sub,
		Username:      c.Username,
		Email:         c.Email,
		EmailVerified: string(c.Verified) == "true" || string(c.Verified) == `"true"`,
		Name:          c.Name,
		Groups:        groupsClaim(raw[p.cfg.GroupsClaim]),
		HD:            stringClaim(c.HD),
	}, nil
}

// stringClaim reads a claim that should be a string; anything else is empty.
func stringClaim(raw json.RawMessage) string {
	var s string
	if len(raw) == 0 || json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

func audience(raw json.RawMessage) ([]string, error) {
	var one string
	if err := json.Unmarshal(raw, &one); err == nil {
		return []string{one}, nil
	}
	var many []string
	err := json.Unmarshal(raw, &many)
	return many, err
}

func unixTime(n *json.Number) (time.Time, bool) {
	if n == nil {
		return time.Time{}, false
	}
	f, err := n.Float64()
	if err != nil || f <= 0 || f > 1e11 {
		return time.Time{}, false
	}
	return time.Unix(int64(f), 0), true
}

// groupsClaim reads a list of strings or one string; anything else means no groups.
func groupsClaim(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var many []string
	if json.Unmarshal(raw, &many) == nil {
		return many
	}
	var one string
	if json.Unmarshal(raw, &one) == nil && one != "" {
		return []string{one}
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
