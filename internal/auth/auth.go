package auth

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	sqlcdb "github.com/nreymundo/moneyrows/internal/auth/internal/db"
)

const (
	SessionCookieName  = "__Host-moneyrows_session"
	OIDCCookieName     = "__Host-moneyrows_oidc"
	sessionIdleTimeout = 7 * 24 * time.Hour
	sessionAbsTimeout  = 30 * 24 * time.Hour
	activityThrottle   = 15 * time.Minute
	loginAttemptTTL    = 10 * time.Minute
	oidcHTTPTimeout    = 10 * time.Second
	dbTimeout          = 5 * time.Second
)

var (
	ErrUnauthorized    = sql.ErrNoRows
	ErrMalformedHeader = errors.New("malformed or duplicate header")
	ErrForbidden       = errors.New("origin or CSRF mismatch")
)

type Config struct{ PublicURL, OIDCIssuer, OIDCClientID, OIDCSecret string }

func (c Config) Validate() error {
	switch {
	case !validHTTPSOrigin(c.PublicURL, false):
		return errors.New("MONEYROWS_PUBLIC_URL must use HTTPS with a valid host and port and no userinfo, query, fragment, or non-root path")
	case !validHTTPSOrigin(c.OIDCIssuer, true):
		return errors.New("MONEYROWS_OIDC_ISSUER must use HTTPS with a valid host and port and no userinfo, query, or fragment")
	case strings.TrimSpace(c.OIDCClientID) == "":
		return errors.New("MONEYROWS_OIDC_CLIENT_ID must not be blank")
	case c.OIDCSecret == "":
		return errors.New("MONEYROWS_OIDC_CLIENT_SECRET_FILE must reference a non-empty secret")
	}
	return nil
}

func validHTTPSOrigin(raw string, allowPath bool) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, "?#") || strings.HasSuffix(u.Host, ":") {
		return false
	}
	p, portErr := net.LookupPort("tcp", u.Port())
	return (u.Port() == "" || (portErr == nil && p >= 1 && p <= 65535)) && (allowPath || u.Path == "" || u.Path == "/")
}

type Authenticator struct {
	Config
	queries *sqlcdb.Queries
	now     func() time.Time
}

func NewAuthenticator(config Config, writer *sql.DB, now func() time.Time) *Authenticator {
	if u, err := url.Parse(config.PublicURL); err == nil {
		u.Host, u.Path = strings.TrimSuffix(strings.ToLower(u.Host), ":443"), strings.TrimSuffix(u.Path, "/")
		config.PublicURL = u.String()
	}
	return &Authenticator{Config: config, queries: sqlcdb.New(writer), now: now}
}

func hashToken(token string) string {
	digest := sha256.Sum256([]byte(token))
	return base64.RawURLEncoding.EncodeToString(digest[:])
}

func setCookie(w http.ResponseWriter, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: maxAge, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
}

func (a *Authenticator) HandleAuth(w http.ResponseWriter, r *http.Request) {
	login := r.URL.Path == "/auth/login"
	returnTo := "/"
	if !login || r.URL.Query().Get("return_to") == "/entry" {
		returnTo = "/entry"
	}
	var location string
	defer func() {
		http.Redirect(w, r, cmp.Or(location, "/sign-in-failed?return_to="+url.QueryEscape(returnTo)), http.StatusFound)
	}()
	ctx, cancel := context.WithTimeout(r.Context(), oidcHTTPTimeout)
	defer cancel()
	ctx = oidc.ClientContext(ctx, &http.Client{Timeout: oidcHTTPTimeout})
	attempt := sqlcdb.ConsumeLoginAttemptRow{}
	code, now := "", a.now()
	if !login {
		query, err := url.ParseQuery(r.URL.RawQuery)
		states, binding := query["state"], r.CookiesNamed(OIDCCookieName)
		if err != nil || len(states) != 1 || states[0] == "" || len(binding) != 1 || binding[0].Value == "" {
			return
		}
		setCookie(w, OIDCCookieName, "", -1)
		attempt, err = a.queries.ConsumeLoginAttempt(ctx, hashToken(states[0]), hashToken(binding[0].Value))
		if err != nil {
			return
		}
		returnTo, code = attempt.ReturnTo, query.Get("code")
		if len(query["code"]) != 1 || code == "" || query.Has("error") || now.UnixMilli() >= attempt.ExpiresAt {
			return
		}
	}
	provider, err := oidc.NewProvider(ctx, a.OIDCIssuer)
	if err != nil {
		return
	}
	config := &oauth2.Config{
		ClientID: a.OIDCClientID, ClientSecret: a.OIDCSecret,
		Endpoint: provider.Endpoint(), RedirectURL: a.PublicURL + "/auth/callback",
		Scopes: []string{oidc.ScopeOpenID},
	}
	if login {
		state, nonce, verifier, binding := rand.Text(), rand.Text(), oauth2.GenerateVerifier(), rand.Text()
		if err := a.queries.CreateLoginAttempt(ctx, hashToken(state), hashToken(binding), nonce, verifier, returnTo, now.Add(loginAttemptTTL).UnixMilli()); err == nil {
			setCookie(w, OIDCCookieName, binding, int(loginAttemptTTL.Seconds()))
			location = config.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier))
		}
		return
	}
	token, err := config.Exchange(ctx, code, oauth2.VerifierOption(attempt.PkceVerifier))
	if err != nil {
		return
	}
	rawIDToken, _ := token.Extra("id_token").(string)
	idToken, err := provider.Verifier(&oidc.Config{ClientID: a.OIDCClientID}).Verify(ctx, rawIDToken)
	if err != nil || idToken.Nonce != attempt.Nonce || idToken.Subject == "" {
		return
	}
	sessionID, csrfToken := rand.Text(), rand.Text()
	if err := a.queries.CreateSession(ctx, hashToken(sessionID), idToken.Issuer, idToken.Subject, csrfToken, now.UnixMilli()); err == nil {
		setCookie(w, SessionCookieName, sessionID, int(sessionAbsTimeout.Seconds()))
		location = returnTo
	}
}

func expiryCutoffs(now time.Time) (int64, int64) {
	return now.Add(-sessionIdleTimeout).UnixMilli(), now.Add(-sessionAbsTimeout).UnixMilli()
}

func (a *Authenticator) session(ctx context.Context, r *http.Request) (string, string, error) {
	cookies := r.CookiesNamed(SessionCookieName)
	if len(r.Header.Values("Authorization")) != 0 || len(cookies) != 1 || cookies[0].Value == "" {
		return "", "", ErrUnauthorized
	}
	idleCutoff, absoluteCutoff := expiryCutoffs(a.now())
	idHash := hashToken(cookies[0].Value)
	csrfToken, err := a.queries.GetSession(ctx, idHash, idleCutoff, absoluteCutoff)
	return idHash, csrfToken, err
}

func (a *Authenticator) Session(r *http.Request) (string, error) {
	activity := r.Header.Values("X-Moneyrows-Activity")
	if len(activity) > 0 && (len(activity) != 1 || activity[0] != "1") {
		return "", ErrMalformedHeader
	}
	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	idHash, csrfToken, err := a.session(ctx, r)
	if err != nil || len(activity) == 0 {
		return csrfToken, err
	}
	now := a.now()
	return csrfToken, a.queries.UpdateSessionActivity(ctx, now.UnixMilli(), idHash, now.UnixMilli()-activityThrottle.Milliseconds())
}

func (a *Authenticator) Logout(w http.ResponseWriter, r *http.Request) error {
	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	idHash, csrfToken, err := a.session(ctx, r)
	origin, header := r.Header.Values("Origin"), r.Header.Values("X-CSRF-Token")
	switch {
	case err != nil:
		return err
	case len(origin) != 1 || len(header) != 1:
		return ErrMalformedHeader
	case origin[0] != a.PublicURL || header[0] != csrfToken:
		return ErrForbidden
	}
	if err := a.queries.DeleteSession(ctx, idHash); err != nil {
		return err
	}
	setCookie(w, SessionCookieName, "", -1)
	return nil
}

func (a *Authenticator) CleanupExpired(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	now := a.now()
	idleCutoff, absoluteCutoff := expiryCutoffs(now)
	if err := a.queries.DeleteExpiredLoginAttempts(ctx, now.UnixMilli()); err != nil {
		return err
	}
	return a.queries.DeleteExpiredSessions(ctx, idleCutoff, absoluteCutoff)
}
