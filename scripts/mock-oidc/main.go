// Command mock-oidc runs a lightweight local OIDC provider for development.
// It auto-approves a synthetic identity, supports logout and failure scenarios,
// and exercises real OIDC discovery, authorization code flow with PKCE, token
// exchange and userinfo. It is never included in the production image.
package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	syntheticSubject = "dev-user-001"
	syntheticEmail   = "dev@moneyrows.localhost"
	syntheticName    = "Development User"
	clientID         = "moneyrows-dev"
)

type provider struct {
	mu        sync.Mutex
	key       *rsa.PrivateKey
	authCodes map[string]authRequest
	failNext  bool
}

type authRequest struct {
	clientID            string
	redirectURI         string
	codeChallenge       string
	codeChallengeMethod string
	nonce               string
	scope               string
	issuer              string
}

func main() {
	addr := getenv("MOCK_OIDC_ADDR", ":9099")
	certFile := os.Getenv("MOCK_OIDC_TLS_CERT")
	keyFile := os.Getenv("MOCK_OIDC_TLS_KEY")
	if (certFile == "") != (keyFile == "") {
		slog.Error("both MOCK_OIDC_TLS_CERT and MOCK_OIDC_TLS_KEY are required for HTTPS")
		os.Exit(1)
	}

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		slog.Error("failed to generate RSA key", "error", err)
		os.Exit(1)
	}

	p := &provider{
		key:       key,
		authCodes: make(map[string]authRequest),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", p.handleDiscovery)
	mux.HandleFunc("GET /authorize", p.handleAuthorize)
	mux.HandleFunc("POST /token", p.handleToken)
	mux.HandleFunc("GET /userinfo", p.handleUserinfo)
	mux.HandleFunc("GET /keys", p.handleJWKS)
	mux.HandleFunc("GET /logout", p.handleLogout)
	mux.HandleFunc("GET /fail", p.handleFailNext)

	server := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	slog.Info("mock OIDC provider listening", "addr", addr, "tls", certFile != "")
	if certFile != "" {
		err = server.ListenAndServeTLS(certFile, keyFile)
	} else {
		err = server.ListenAndServe()
	}
	if err != nil {
		slog.Error("server failed", "error", err)
		os.Exit(1)
	}
}

func (p *provider) handleDiscovery(w http.ResponseWriter, r *http.Request) {
	issuer := requestIssuer(r)
	writeJSON(w, map[string]any{
		"issuer":                                issuer,
		"authorization_endpoint":                issuer + "/authorize",
		"token_endpoint":                        issuer + "/token",
		"userinfo_endpoint":                     issuer + "/userinfo",
		"jwks_uri":                              issuer + "/keys",
		"end_session_endpoint":                  issuer + "/logout",
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"scopes_supported":                      []string{"openid", "profile", "email"},
		"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post", "none"},
		"claims_supported":                      []string{"sub", "iss", "aud", "exp", "iat", "email", "name"},
		"code_challenge_methods_supported":      []string{"S256", "plain"},
	})
}

func (p *provider) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	if q.Get("fail") == "1" {
		http.Error(w, "simulated provider failure", http.StatusInternalServerError)
		return
	}

	redirectURI := q.Get("redirect_uri")
	state := q.Get("state")
	if redirectURI == "" {
		http.Error(w, "missing redirect_uri", http.StatusBadRequest)
		return
	}

	code := randomString(32)
	p.mu.Lock()
	p.authCodes[code] = authRequest{
		clientID:            q.Get("client_id"),
		redirectURI:         redirectURI,
		codeChallenge:       q.Get("code_challenge"),
		codeChallengeMethod: q.Get("code_challenge_method"),
		nonce:               q.Get("nonce"),
		scope:               q.Get("scope"),
		issuer:              requestIssuer(r),
	}
	p.mu.Unlock()

	// Auto-approve: redirect immediately with the authorization code.
	separator := "?"
	if strings.Contains(redirectURI, "?") {
		separator = "&"
	}
	location := fmt.Sprintf("%s%scode=%s&state=%s", redirectURI, separator, code, state)
	http.Redirect(w, r, location, http.StatusFound)
}

func (p *provider) handleToken(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}

	if r.Form.Get("grant_type") != "authorization_code" {
		writeOAuthError(w, "unsupported_grant_type", "only authorization_code is supported")
		return
	}

	code := r.Form.Get("code")
	p.mu.Lock()
	if p.failNext {
		p.failNext = false
		p.mu.Unlock()
		writeOAuthError(w, "server_error", "simulated provider failure")
		return
	}
	req, ok := p.authCodes[code]
	delete(p.authCodes, code)
	p.mu.Unlock()

	if !ok {
		writeOAuthError(w, "invalid_grant", "unknown or expired authorization code")
		return
	}

	if r.Form.Get("redirect_uri") != req.redirectURI {
		writeOAuthError(w, "invalid_grant", "redirect_uri mismatch")
		return
	}

	// Verify PKCE if a challenge was provided.
	if req.codeChallenge != "" {
		verifier := r.Form.Get("code_verifier")
		if !verifyPKCE(req.codeChallenge, req.codeChallengeMethod, verifier) {
			writeOAuthError(w, "invalid_grant", "PKCE verification failed")
			return
		}
	}

	now := time.Now()
	idToken, err := p.signIDToken(req.issuer, req.nonce, now)
	if err != nil {
		slog.Error("failed to sign ID token", "error", err)
		writeOAuthError(w, "server_error", "token signing failed")
		return
	}
	accessToken := randomString(32)

	writeJSON(w, map[string]any{
		"access_token": accessToken,
		"token_type":   "Bearer",
		"expires_in":   3600,
		"id_token":     idToken,
		"scope":        req.scope,
	})
}

func (p *provider) handleUserinfo(w http.ResponseWriter, r *http.Request) {
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") {
		writeOAuthError(w, "invalid_token", "missing bearer token")
		return
	}
	writeJSON(w, map[string]any{
		"sub":   syntheticSubject,
		"email": syntheticEmail,
		"name":  syntheticName,
	})
}

func (p *provider) handleJWKS(w http.ResponseWriter, r *http.Request) {
	n := base64.RawURLEncoding.EncodeToString(p.key.N.Bytes())
	e := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(p.key.E)).Bytes())
	writeJSON(w, map[string]any{
		"keys": []map[string]string{
			{
				"kty": "RSA",
				"use": "sig",
				"kid": "mock-key-1",
				"alg": "RS256",
				"n":   n,
				"e":   e,
			},
		},
	})
}

func (p *provider) handleLogout(w http.ResponseWriter, r *http.Request) {
	postLogoutRedirect := r.URL.Query().Get("post_logout_redirect_uri")
	if postLogoutRedirect != "" {
		http.Redirect(w, r, postLogoutRedirect, http.StatusFound)
		return
	}
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, "logged out")
}

func (p *provider) handleFailNext(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	p.failNext = true
	p.mu.Unlock()
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, "next token request will fail")
}

// requestIssuer derives discovery and token issuers from the actual request
// origin, including Docker's dynamically assigned host port.
func requestIssuer(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// signIDToken creates a signed RS256 JWT ID token.
func (p *provider) signIDToken(issuer, nonce string, now time.Time) (string, error) {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT","kid":"mock-key-1"}`))
	claims := map[string]any{
		"iss":   issuer,
		"sub":   syntheticSubject,
		"aud":   clientID,
		"exp":   now.Add(time.Hour).Unix(),
		"iat":   now.Unix(),
		"email": syntheticEmail,
		"name":  syntheticName,
	}
	if nonce != "" {
		claims["nonce"] = nonce
	}
	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("marshal claims: %w", err)
	}
	payload := base64.RawURLEncoding.EncodeToString(claimsJSON)
	signingInput := header + "." + payload

	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, p.key, crypto.SHA256, digest[:])
	if err != nil {
		return "", fmt.Errorf("sign token: %w", err)
	}
	signature := base64.RawURLEncoding.EncodeToString(sig)
	return signingInput + "." + signature, nil
}

func verifyPKCE(challenge, method, verifier string) bool {
	if method == "plain" {
		return challenge == verifier
	}
	// S256
	digest := sha256.Sum256([]byte(verifier))
	computed := base64.RawURLEncoding.EncodeToString(digest[:])
	return challenge == computed
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Error("mock OIDC: failed to encode response", "error", err)
	}
}

func writeOAuthError(w http.ResponseWriter, code, description string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	if err := json.NewEncoder(w).Encode(map[string]string{
		"error":             code,
		"error_description": description,
	}); err != nil {
		slog.Error("mock OIDC: failed to encode error response", "error", err)
	}
}

func randomString(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
