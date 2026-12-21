package auth

// fm's sign-in API: the device flow and its tokens (protocol "Device flow").

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/makspost5/Flagman/hub/internal/api"
)

// How often, per address, fm may ask for device codes, and how often a person may enter
// codes on the /device page (protocol "Device flow").
const (
	maxCodeRequests = 10
	codeRequestSpan = 10 * time.Minute
	maxCodeEntries  = 20
	codeEntrySpan   = 15 * time.Minute
)

const deviceGrant = "urn:ietf:params:oauth:grant-type:device_code"

// deviceSignIn reports whether a person can confirm a device code: the hub needs its base
// URL for the page and a way to sign people in through SSO.
func (s *Service) deviceSignIn() bool {
	return s.origin != "" && (s.oidc != nil || len(s.cfg.TrustedProxies) > 0)
}

type deviceCodeRequest struct{}

type deviceCodeAnswer struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// DeviceCode serves POST /api/v1/device/code: starts a device sign-in of fm (no credentials).
func (s *Service) DeviceCode(w http.ResponseWriter, r *http.Request) {
	if !s.deviceSignIn() {
		api.Error(w, http.StatusNotFound, "not_found",
			"sign-in for fm is not set up on this hub: it needs FLAGMAN_HUB_BASE_URL and sign-in through SSO")
		return
	}
	if !api.ReadJSON(w, r, api.SmallBody, &deviceCodeRequest{}) {
		return
	}
	addr := s.clientAddr(r)
	if !s.codeRequests.allow(rateKey(addr), s.now()) {
		w.Header().Set("Retry-After", strconv.Itoa(int(codeRequestSpan/time.Second)))
		api.Error(w, http.StatusTooManyRequests, "rate_limited", "too many sign-ins from this address; wait a few minutes")
		return
	}
	device, user, err := s.tokens.newDevice(r.Context(), addr, r.UserAgent())
	if errors.Is(err, errTooManyCodes) {
		s.log.Warn("device sign-in: too many codes waiting", "remote", addr)
		w.Header().Set("Retry-After", "60")
		api.Error(w, http.StatusTooManyRequests, "rate_limited", "too many sign-ins are waiting; try again in a minute")
		return
	}
	if err != nil {
		s.log.Error("device sign-in: store code", "err", err)
		api.Error(w, http.StatusInternalServerError, "internal", "the hub could not start the sign-in")
		return
	}
	page := strings.TrimRight(s.cfg.BaseURL, "/") + "/device"
	api.JSON(w, http.StatusOK, deviceCodeAnswer{
		DeviceCode:              device,
		UserCode:                formatUserCode(user),
		VerificationURI:         page,
		VerificationURIComplete: page + "?code=" + formatUserCode(user),
		ExpiresIn:               int(DeviceCodeTTL / time.Second),
		Interval:                int(DeviceInterval / time.Second),
	})
}

type tokenRequest struct {
	GrantType    *string `json:"grant_type"`
	DeviceCode   *string `json:"device_code"`
	RefreshToken *string `json:"refresh_token"`
}

type tokenUser struct {
	ID    string  `json:"id"`
	Login string  `json:"login"`
	Name  *string `json:"name"`
}

type tokenAnswer struct {
	AccessToken  string    `json:"access_token"`
	TokenType    string    `json:"token_type"`
	ExpiresIn    int       `json:"expires_in"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	User         tokenUser `json:"user"`
}

var pollMessages = map[pollResult]string{
	pollPending:  "the code is not confirmed yet",
	pollSlowDown: "polling too often; wait 5 seconds longer between polls",
	pollDenied:   "the sign-in was declined",
	pollExpired:  "the code has expired; start the sign-in again",
	pollInvalid:  "the device code is not valid or has been used",
}

// Token serves POST /api/v1/token: fm polls with the device code, or refreshes (no credentials).
func (s *Service) Token(w http.ResponseWriter, r *http.Request) {
	var req tokenRequest
	if !api.ReadJSON(w, r, api.SmallBody, &req) {
		return
	}
	switch {
	case req.GrantType == nil:
		api.Invalid(w, "grant_type", "grant_type is required")
	case *req.GrantType == deviceGrant:
		if req.RefreshToken != nil {
			unknownField(w, "refresh_token")
			return
		}
		if req.DeviceCode == nil || *req.DeviceCode == "" {
			api.Invalid(w, "device_code", "device_code is required")
			return
		}
		g, res, err := s.tokens.poll(r.Context(), *req.DeviceCode)
		if err != nil {
			s.log.Error("device sign-in: poll", "err", err)
			api.Error(w, http.StatusInternalServerError, "internal", "the hub could not check the code")
			return
		}
		if res != "" {
			api.Error(w, http.StatusBadRequest, string(res), pollMessages[res])
			return
		}
		s.audit("token_issued", "user", g.User.ID, "login", g.User.Login, "token", g.RefreshID,
			"remote", s.clientAddr(r))
		s.writeGrant(w, g)
	case *req.GrantType == "refresh_token":
		if req.DeviceCode != nil {
			unknownField(w, "device_code")
			return
		}
		if req.RefreshToken == nil || *req.RefreshToken == "" {
			api.Invalid(w, "refresh_token", "refresh_token is required")
			return
		}
		g, res, err := s.tokens.refresh(r.Context(), *req.RefreshToken)
		if err != nil {
			s.log.Error("refresh", "err", err)
			api.Error(w, http.StatusInternalServerError, "internal", "the hub could not check the token")
			return
		}
		if res == refreshReused {
			s.audit("access_removed", "user", g.User.ID, "token", g.RefreshID, "reason", "refresh_reused",
				"remote", s.clientAddr(r))
		}
		if res != refreshOK {
			api.Error(w, http.StatusBadRequest, "invalid_grant", "the refresh token is revoked or expired; sign in again")
			return
		}
		s.writeGrant(w, g)
	default:
		api.Error(w, http.StatusBadRequest, "unsupported_grant_type", "the hub does not know this grant_type")
	}
}

func unknownField(w http.ResponseWriter, name string) {
	api.ErrorField(w, http.StatusBadRequest, "unknown_field", "this field does not belong to this grant_type", &name, nil)
}

func (s *Service) writeGrant(w http.ResponseWriter, g tokenGrant) {
	u := tokenUser{ID: g.User.ID, Login: g.User.Login}
	if g.User.Name != "" {
		u.Name = &g.User.Name
	}
	api.JSON(w, http.StatusOK, tokenAnswer{
		AccessToken:  g.Access,
		TokenType:    "Bearer",
		ExpiresIn:    int(AccessTokenTTL / time.Second),
		RefreshToken: g.Refresh,
		User:         u,
	})
}

type revokeRequest struct {
	Token *string `json:"token"`
}

// Revoke serves POST /api/v1/token/revoke. It always answers 204, also for an unknown token (RFC 7009 2.2).
func (s *Service) Revoke(w http.ResponseWriter, r *http.Request) {
	var req revokeRequest
	if !api.ReadJSON(w, r, api.SmallBody, &req) {
		return
	}
	if req.Token == nil || *req.Token == "" {
		api.Invalid(w, "token", "token is required")
		return
	}
	userID, err := s.tokens.revokeToken(r.Context(), *req.Token)
	if err != nil {
		s.log.Error("revoke", "err", err)
		api.Error(w, http.StatusInternalServerError, "internal", "the hub could not revoke the token")
		return
	}
	if userID != "" {
		s.audit("token_revoked", "user", userID, "by", "client", "remote", s.clientAddr(r))
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}
