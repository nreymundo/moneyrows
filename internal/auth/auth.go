package auth

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/google/uuid"
	"golang.org/x/oauth2"
	"golang.org/x/text/unicode/norm"

	sqlcdb "github.com/nreymundo/moneyrows/internal/auth/internal/db"
	"github.com/nreymundo/moneyrows/internal/diagnostics"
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
	maxTokenNameRunes  = 200
)

var (
	ErrUnauthorized    = sql.ErrNoRows
	ErrMalformedHeader = errors.New("malformed or duplicate header")
	ErrForbidden       = errors.New("origin or CSRF mismatch")
	ErrInvalidTokenID  = errors.New("invalid automation token id")
	ErrTokenNotFound   = errors.New("automation token not found")
)

type (
	ValidationError struct{ Field, Code string }
	Identity        struct{ Issuer, Subject string }
	AutomationToken struct {
		ID        string
		Name      string
		CreatedAt time.Time
		RevokedAt *time.Time
	}
	CreatedAutomationToken struct {
		AutomationToken
		Secret string
	}
)

func (e *ValidationError) Error() string { return "validation failed" }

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
	metrics *diagnostics.Metrics
}

func NewAuthenticator(config Config, writer *sql.DB, now func() time.Time, metrics *diagnostics.Metrics) *Authenticator {
	origin := strings.TrimSuffix(strings.ToLower(config.PublicURL), "/")
	config.PublicURL = strings.TrimSuffix(origin, ":443")
	return &Authenticator{Config: config, queries: sqlcdb.New(writer), now: now, metrics: metrics}
}

func hashToken(token string) string {
	digest := sha256.Sum256([]byte(token))
	return base64.RawURLEncoding.EncodeToString(digest[:])
}

func setCookie(w http.ResponseWriter, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: maxAge, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
}

func allowedReturnTo(path string) string {
	if path == "/entry" || path == "/transactions" || path == "/transactions/trash" || path == "/references" || path == "/tokens" {
		return path
	}
	return "/"
}

func (a *Authenticator) HandleAuth(w http.ResponseWriter, r *http.Request) {
	login := r.URL.Path == "/auth/login"
	returnTo := "/entry"
	if login {
		returnTo = allowedReturnTo(r.URL.Query().Get("return_to"))
	}
	var location string
	reason := "signin_failed"
	defer func() {
		if location == "" {
			a.metrics.ObserveSignInFailure()
			slog.Warn("sign-in failed", "code", reason)
		}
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
			reason = "signin_request_invalid"
			return
		}
		setCookie(w, OIDCCookieName, "", -1)
		start := time.Now()
		attempt, err = a.queries.ConsumeLoginAttempt(ctx, hashToken(states[0]), hashToken(binding[0].Value))
		a.metrics.ObserveSQLOperation("consume_login_attempt", start, err)
		if err != nil {
			reason = "signin_attempt_invalid"
			return
		}
		returnTo, code = allowedReturnTo(attempt.ReturnTo), query.Get("code")
		if len(query["code"]) != 1 || code == "" || query.Has("error") || now.UnixMilli() >= attempt.ExpiresAt {
			reason = "signin_attempt_invalid"
			return
		}
	}
	provider, err := oidc.NewProvider(ctx, a.OIDCIssuer)
	if err != nil {
		reason = "signin_provider_unreachable"
		return
	}
	config := &oauth2.Config{
		ClientID: a.OIDCClientID, ClientSecret: a.OIDCSecret,
		Endpoint: provider.Endpoint(), RedirectURL: a.PublicURL + "/auth/callback",
		Scopes: []string{oidc.ScopeOpenID},
	}
	if login {
		state, nonce, verifier, binding := rand.Text(), rand.Text(), oauth2.GenerateVerifier(), rand.Text()
		start := time.Now()
		createErr := a.queries.CreateLoginAttempt(ctx, hashToken(state), hashToken(binding), nonce, verifier, returnTo, now.Add(loginAttemptTTL).UnixMilli())
		a.metrics.ObserveSQLOperation("create_login_attempt", start, createErr)
		if createErr == nil {
			setCookie(w, OIDCCookieName, binding, int(loginAttemptTTL.Seconds()))
			location = config.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier))
		} else {
			reason = "signin_storage_failed"
		}
		return
	}
	token, err := config.Exchange(ctx, code, oauth2.VerifierOption(attempt.PkceVerifier))
	if err != nil {
		reason = "signin_token_rejected"
		return
	}
	rawIDToken, _ := token.Extra("id_token").(string)
	idToken, err := provider.Verifier(&oidc.Config{ClientID: a.OIDCClientID}).Verify(ctx, rawIDToken)
	if err != nil || idToken.Nonce != attempt.Nonce || idToken.Subject == "" {
		reason = "signin_token_rejected"
		return
	}
	sessionID, csrfToken := rand.Text(), rand.Text()
	start := time.Now()
	sessionErr := a.queries.CreateSession(ctx, hashToken(sessionID), idToken.Issuer, idToken.Subject, csrfToken, now.UnixMilli())
	a.metrics.ObserveSQLOperation("create_session", start, sessionErr)
	if sessionErr == nil {
		setCookie(w, SessionCookieName, sessionID, int(sessionAbsTimeout.Seconds()))
		location = returnTo
		slog.Info("session created")
	} else {
		reason = "signin_storage_failed"
	}
}

func expiryCutoffs(now time.Time) (int64, int64) {
	return now.Add(-sessionIdleTimeout).UnixMilli(), now.Add(-sessionAbsTimeout).UnixMilli()
}

func (a *Authenticator) verifyBearer(ctx context.Context, r *http.Request) error {
	authHeaders := r.Header.Values("Authorization")
	if len(r.CookiesNamed(SessionCookieName)) > 0 || len(authHeaders) != 1 {
		a.metrics.ObserveAuthRejected("unauthorized")
		return ErrUnauthorized
	}
	scheme, token, ok := strings.Cut(authHeaders[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || token == "" || strings.ContainsAny(token, " \t\r\n") {
		a.metrics.ObserveAuthRejected("unauthorized")
		return ErrUnauthorized
	}
	start := time.Now()
	_, err := a.queries.GetActiveAutomationTokenByHash(ctx, sql.NullString{String: hashToken(token), Valid: true})
	a.metrics.ObserveSQLOperation("get_automation_token", start, err)
	if errors.Is(err, ErrUnauthorized) {
		a.metrics.ObserveAuthRejected("unauthorized")
	}
	return err
}

func (a *Authenticator) session(ctx context.Context, r *http.Request) (string, sqlcdb.GetSessionRow, error) {
	if len(r.Header.Values("Authorization")) > 0 {
		if err := a.verifyBearer(ctx, r); err != nil {
			return "", sqlcdb.GetSessionRow{}, err
		}
		a.metrics.ObserveAuthRejected("forbidden")
		return "", sqlcdb.GetSessionRow{}, ErrForbidden
	}
	cookies := r.CookiesNamed(SessionCookieName)
	if len(cookies) != 1 || cookies[0].Value == "" {
		a.metrics.ObserveAuthRejected("unauthorized")
		return "", sqlcdb.GetSessionRow{}, ErrUnauthorized
	}
	idleCutoff, absoluteCutoff := expiryCutoffs(a.now())
	idHash := hashToken(cookies[0].Value)
	start := time.Now()
	row, err := a.queries.GetSession(ctx, idHash, idleCutoff, absoluteCutoff)
	a.metrics.ObserveSQLOperation("get_session", start, err)
	if errors.Is(err, ErrUnauthorized) {
		a.metrics.ObserveAuthRejected("unauthorized")
	}
	return idHash, row, err
}

func (a *Authenticator) Session(r *http.Request) (string, error) {
	activity := r.Header.Values("X-Moneyrows-Activity")
	if len(activity) > 0 && (len(activity) != 1 || activity[0] != "1") {
		a.metrics.ObserveAuthRejected("malformed")
		return "", ErrMalformedHeader
	}
	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	idHash, row, err := a.session(ctx, r)
	if err != nil || len(activity) == 0 {
		return row.CsrfToken, err
	}
	now := a.now()
	start := time.Now()
	err = a.queries.UpdateSessionActivity(ctx, now.UnixMilli(), idHash, now.UnixMilli()-activityThrottle.Milliseconds())
	a.metrics.ObserveSQLOperation("update_session_activity", start, err)
	return row.CsrfToken, err
}

func (a *Authenticator) AuthorizeSessionOrBearer(r *http.Request) error {
	if len(r.Header.Values("Authorization")) == 0 {
		_, err := a.Session(r)
		return err
	}
	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	return a.verifyBearer(ctx, r)
}

func (a *Authenticator) browserWriteSession(ctx context.Context, r *http.Request) (string, sqlcdb.GetSessionRow, error) {
	idHash, row, err := a.session(ctx, r)
	origin, header := r.Header.Values("Origin"), r.Header.Values("X-CSRF-Token")
	switch {
	case err != nil:
		return "", sqlcdb.GetSessionRow{}, err
	case len(origin) != 1 || len(header) != 1:
		a.metrics.ObserveAuthRejected("malformed")
		return "", sqlcdb.GetSessionRow{}, ErrMalformedHeader
	case origin[0] != a.PublicURL || header[0] != row.CsrfToken:
		a.metrics.ObserveAuthRejected("forbidden")
		return "", sqlcdb.GetSessionRow{}, ErrForbidden
	}
	return idHash, row, nil
}

func (a *Authenticator) AuthorizeBrowserWrite(r *http.Request) error {
	_, err := a.AuthorizeBrowserWriteIdentity(r)
	return err
}

func (a *Authenticator) AuthorizeBrowserWriteIdentity(r *http.Request) (Identity, error) {
	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	_, row, err := a.browserWriteSession(ctx, r)
	return Identity{Issuer: row.Issuer, Subject: row.Subject}, err
}

func (a *Authenticator) Logout(w http.ResponseWriter, r *http.Request) error {
	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	idHash, _, err := a.browserWriteSession(ctx, r)
	if err != nil {
		return err
	}
	start := time.Now()
	err = a.queries.DeleteSession(ctx, idHash)
	a.metrics.ObserveSQLOperation("delete_session", start, err)
	if err != nil {
		return err
	}
	setCookie(w, SessionCookieName, "", -1)
	slog.Info("session revoked")
	return nil
}

func normalizeTokenName(raw string) (string, string) {
	if !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) {
		return "", "invalid_name"
	}
	display := norm.NFC.String(strings.Join(strings.Fields(raw), " "))
	if display == "" {
		return "", "required"
	}
	if utf8.RuneCountInString(display) > maxTokenNameRunes {
		return "", "too_long"
	}
	return display, ""
}

func validUUIDv4(raw string) bool {
	u, err := uuid.Parse(raw)
	return err == nil && len(raw) == 36 && u.Version() == 4 && u.Variant() == uuid.RFC4122 && raw == u.String()
}

func (a *Authenticator) ListAutomationTokens(ctx context.Context) ([]AutomationToken, error) {
	qCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	start := time.Now()
	rows, err := a.queries.ListAutomationTokens(qCtx)
	a.metrics.ObserveSQLOperation("list_automation_tokens", start, err)
	if err != nil {
		return nil, err
	}
	out := make([]AutomationToken, len(rows))
	for i, r := range rows {
		tok := AutomationToken{ID: r.ID, Name: r.Name, CreatedAt: time.UnixMilli(r.CreatedAt).UTC()}
		if r.RevokedAt.Valid {
			t := time.UnixMilli(r.RevokedAt.Int64).UTC()
			tok.RevokedAt = &t
		}
		out[i] = tok
	}
	return out, nil
}

func (a *Authenticator) CreateAutomationToken(ctx context.Context, identity Identity, rawName string) (CreatedAutomationToken, error) {
	display, code := normalizeTokenName(rawName)
	if code != "" {
		return CreatedAutomationToken{}, &ValidationError{Field: "name", Code: code}
	}
	id, err := uuid.NewRandom()
	if err != nil {
		return CreatedAutomationToken{}, err
	}
	secret, nowMs := "mr_"+rand.Text()+rand.Text(), a.now().UnixMilli()
	qCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	start := time.Now()
	err = a.queries.CreateAutomationToken(qCtx, id.String(), display, sql.NullString{String: hashToken(secret), Valid: true}, identity.Issuer, identity.Subject, nowMs)
	a.metrics.ObserveSQLOperation("create_automation_token", start, err)
	if err != nil {
		return CreatedAutomationToken{}, err
	}
	slog.Info("automation token created")
	return CreatedAutomationToken{
		AutomationToken: AutomationToken{ID: id.String(), Name: display, CreatedAt: time.UnixMilli(nowMs).UTC()},
		Secret:          secret,
	}, nil
}

func (a *Authenticator) RevokeAutomationToken(ctx context.Context, id string) error {
	if !validUUIDv4(id) {
		return ErrInvalidTokenID
	}
	qCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	start := time.Now()
	rows, err := a.queries.RevokeAutomationToken(qCtx, a.now().UnixMilli(), id)
	a.metrics.ObserveSQLOperation("revoke_automation_token", start, err)
	if err != nil {
		return err
	}
	if rows == 0 {
		return ErrTokenNotFound
	}
	slog.Info("automation token revoked")
	return nil
}

func (a *Authenticator) CleanupExpired(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	now := a.now()
	idleCutoff, absoluteCutoff := expiryCutoffs(now)
	start := time.Now()
	err := a.queries.DeleteExpiredLoginAttempts(ctx, now.UnixMilli())
	a.metrics.ObserveSQLOperation("delete_expired_login_attempts", start, err)
	if err != nil {
		return err
	}
	start = time.Now()
	err = a.queries.DeleteExpiredSessions(ctx, idleCutoff, absoluteCutoff)
	a.metrics.ObserveSQLOperation("delete_expired_sessions", start, err)
	return err
}
