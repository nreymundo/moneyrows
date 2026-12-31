package main

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nreymundo/moneyrows/internal/auth"
	"github.com/nreymundo/moneyrows/internal/database"
	"github.com/nreymundo/moneyrows/internal/diagnostics"
	"github.com/nreymundo/moneyrows/internal/httpapi"
	"github.com/nreymundo/moneyrows/internal/httpapi/generated"
	"github.com/nreymundo/moneyrows/internal/reports"
	"github.com/nreymundo/moneyrows/internal/transactions"
)

func TestIntegration(t *testing.T) {
	require := func(ok bool, format string, args ...any) {
		t.Helper()
		if !ok {
			t.Fatalf(format, args...)
		}
	}
	must := func(err error) { t.Helper(); require(err == nil, "%v", err) }
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	must(err)
	p := &provider{key: key, authCodes: map[string]authRequest{}}
	var providerDown atomic.Bool
	mux := newMux(p)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if providerDown.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	dbPath := t.TempDir() + "/moneyrows.db"
	db, err := database.Init(t.Context(), dbPath)
	must(err)
	t.Cleanup(func() { _ = db.Close() })
	config := auth.Config{PublicURL: "https://APP.EXAMPLE.COM:443/", OIDCIssuer: srv.URL,
		OIDCClientID: clientID, OIDCSecret: strings.TrimSpace(syntheticClientSecret)}
	canonical := "https://app.example.com"
	for _, raw := range []string{"http://app.example.com", "https://app.example.com/path", "https://user@app.example.com", "https://app.example.com:"} {
		require((auth.Config{PublicURL: raw, OIDCIssuer: "https://oidc.example.com", OIDCClientID: "client", OIDCSecret: "secret"}).Validate() != nil, "PublicURL %q accepted", raw)
	}
	now := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	clock := func() time.Time { return now }
	var logBuf bytes.Buffer
	prevLogger := slog.Default()
	slog.SetDefault(diagnostics.NewLogger(&logBuf, slog.LevelDebug, "test"))
	t.Cleanup(func() { slog.SetDefault(prevLogger) })
	metrics := diagnostics.NewMetrics()
	var a *auth.Authenticator
	newHandler := func() http.Handler {
		a = auth.NewAuthenticator(config, db.Writer(), clock, metrics)
		return httpapi.NewHandler(nil, a, transactions.NewService(db.Writer(), db.Reader(), clock, metrics), reports.NewService(db.Reader(), metrics))
	}
	handler := newHandler()
	requestBody := func(method, path string, cookie *http.Cookie, headers http.Header, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		maps.Copy(req.Header, headers.Clone())
		if cookie != nil {
			req.AddCookie(cookie)
		}
		handler.ServeHTTP(rec, req)
		require(rec.Code == want, "%s %s status = %d, want %d; body = %s", method, path, rec.Code, want, rec.Body.String())
		require(want < 400 || !strings.HasPrefix(path, "/api/") || (rec.Header().Get("Content-Type") == "application/problem+json" && rec.Header().Get("Cache-Control") == "no-store"), "API error headers = %v", rec.Header())
		return rec
	}
	request := func(method, path string, cookie *http.Cookie, headers http.Header, want int) *httptest.ResponseRecorder {
		t.Helper()
		return requestBody(method, path, cookie, headers, "", want)
	}
	login := func(returnTo, bad string) (string, *http.Cookie) {
		t.Helper()
		forwarded := http.Header{"X-Forwarded-Host": {"evil.example"}, "X-Forwarded-Proto": {"http"}}
		rec := request(http.MethodGet, "/auth/login?return_to="+returnTo, nil, forwarded, http.StatusFound)
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, rec.Header().Get("Location"), nil)
		query := req.URL.Query()
		require(query.Get("state") != "" && query.Get("nonce") != "" && query.Get("code_challenge") != "" && query.Get("code_challenge_method") == "S256" && query.Get("redirect_uri") == canonical+"/auth/callback", "bad authorize request: %v", query)
		if bad == "issuer" {
			req.Host = "wrong.example.com"
		} else if bad == "failure" {
			p.handleFailNext(httptest.NewRecorder(), nil)
		} else if bad != "" {
			query.Set(bad, "wrong")
			req.URL.RawQuery = query.Encode()
		}
		ar := httptest.NewRecorder()
		p.handleAuthorize(ar, req)
		cookies := rec.Result().Cookies()
		require(ar.Code == http.StatusFound && len(cookies) == 1 && cookies[0].Name == auth.OIDCCookieName, "invalid login response: status = %d, cookies = %v", ar.Code, cookies)
		return ar.Header().Get("Location"), cookies[0]
	}
	finish := func(callback string, binding *http.Cookie, want string) *http.Cookie {
		t.Helper()
		rec := request(http.MethodGet, callback, binding, nil, http.StatusFound)
		require(rec.Header().Get("Location") == want, "location = %q, want %q", rec.Header().Get("Location"), want)
		cookies := rec.Result().Cookies()
		byName := map[string]*http.Cookie{}
		for _, c := range cookies {
			byName[c.Name] = c
		}
		session, oidc := byName[auth.SessionCookieName], byName[auth.OIDCCookieName]
		if session == nil {
			return nil
		}
		require(!strings.HasPrefix(want, "/sign-in-failed") && len(cookies) == 2 && oidc != nil && oidc.MaxAge == -1, "bad cookies: %v", cookies)
		require(session.Secure && session.HttpOnly && session.SameSite == http.SameSiteLaxMode && session.Path == "/" && session.Domain == "" && session.MaxAge == int((30*24*time.Hour).Seconds()), "bad: %+v", session)
		return session
	}
	csrf := func(session *http.Cookie) string {
		t.Helper()
		rec := request(http.MethodGet, "/api/v1/session", session, nil, http.StatusOK)
		var body map[string]string
		must(json.NewDecoder(rec.Body).Decode(&body))
		require(rec.Header().Get("Content-Type") == "application/json" && rec.Header().Get("Cache-Control") == "no-store" && body["csrf_token"] != "", "invalid session response: headers = %v, body = %v", rec.Header(), body)
		return body["csrf_token"]
	}
	scalar := func(query string) int64 {
		t.Helper()
		var value int64
		must(db.Writer().QueryRowContext(t.Context(), query).Scan(&value))
		return value
	}

	failure := "/sign-in-failed?return_to=%2Fentry"
	callback, binding := login("/entry", "")
	finish(strings.Replace(callback, "&state=", "&state=wrong", 1), binding, failure)
	finish(callback, &http.Cookie{Name: auth.OIDCCookieName, Value: "wrong"}, failure)
	finish(strings.Replace(callback, "code=", "error=access_denied&ignored=", 1), binding, failure)
	callback, binding = login("/entry", "")
	now = now.Add(11 * time.Minute)
	finish(callback, nil, failure)
	finish(callback, binding, failure)
	for _, bad := range []string{"nonce", "code_challenge", "issuer", "failure"} {
		callback, binding = login("/entry", bad)
		finish(callback, binding, failure)
	}
	callback, binding = login("/entry", "")
	sessionA := finish(callback, binding, "/entry")
	finish(callback, binding, failure)
	callback, binding = login("/transactions", "")
	sessionTx := finish(callback, binding, "/transactions")
	request(http.MethodPost, "/api/v1/logout", sessionTx, http.Header{"Origin": {canonical}, "X-Csrf-Token": {csrf(sessionTx)}}, http.StatusNoContent)
	callback, binding = login("/transactions/trash", "")
	sessionTrash := finish(callback, binding, "/transactions/trash")
	request(http.MethodPost, "/api/v1/logout", sessionTrash, http.Header{"Origin": {canonical}, "X-Csrf-Token": {csrf(sessionTrash)}}, http.StatusNoContent)
	callback, binding = login("/tokens", "")
	sessionTokens := finish(callback, binding, "/tokens")
	request(http.MethodPost, "/api/v1/logout", sessionTokens, http.Header{"Origin": {canonical}, "X-Csrf-Token": {csrf(sessionTokens)}}, http.StatusNoContent)
	callback, binding = login("/transactions?date_from=2026-01-01", "")
	sessionTxBad := finish(callback, binding, "/")
	request(http.MethodPost, "/api/v1/logout", sessionTxBad, http.Header{"Origin": {canonical}, "X-Csrf-Token": {csrf(sessionTxBad)}}, http.StatusNoContent)
	callback, binding = login("https://external.example", "")
	sessionB := finish(callback, binding, "/")
	login("/", "")
	require(scalar("SELECT count(*) FROM login_attempts") == 1 && scalar("SELECT count(*) FROM browser_sessions") == 2, "leftover attempts or sessions are wrong")
	base := now
	digest := sha256.Sum256([]byte(sessionA.Value))
	var issuer, subject string
	must(db.Writer().QueryRowContext(t.Context(), "SELECT issuer, subject FROM browser_sessions WHERE id_hash = ?", base64.RawURLEncoding.EncodeToString(digest[:])).Scan(&issuer, &subject))
	require(issuer == srv.URL && subject == syntheticSubject, "stored identity = %q, %q", issuer, subject)
	csrfA := csrf(sessionA)
	tokAHeaders := http.Header{"Origin": {canonical}, "X-Csrf-Token": {csrfA}, "Content-Type": {"application/json"}}
	tokASecretRec := requestBody(http.MethodPost, "/api/v1/tokens", sessionA, tokAHeaders, `{"name":"  Home\tScript  "}`, http.StatusCreated)
	require(tokASecretRec.Header().Get("Cache-Control") == "no-store", "token create cache header = %v", tokASecretRec.Header())
	var tokA generated.CreatedAutomationToken
	must(json.NewDecoder(tokASecretRec.Body).Decode(&tokA))
	require(tokA.Id != "" && tokA.Name == "Home Script" && len(tokA.Secret) >= 43 && tokA.CreatedAt.Equal(now), "created token A = %+v", tokA)
	tokADigest := sha256.Sum256([]byte(tokA.Secret))
	tokAHash := base64.RawURLEncoding.EncodeToString(tokADigest[:])
	var storedHash sql.NullString
	var tokIssuer, tokSubject string
	var tokRevoked sql.NullInt64
	must(db.Writer().QueryRowContext(t.Context(), "SELECT secret_hash, issuer, subject, revoked_at FROM automation_tokens WHERE id = ?", tokA.Id).Scan(&storedHash, &tokIssuer, &tokSubject, &tokRevoked))
	require(storedHash.Valid && storedHash.String == tokAHash && storedHash.String != tokA.Secret && tokIssuer == srv.URL && tokSubject == syntheticSubject && !tokRevoked.Valid, "stored token A = %v %q %q %v", storedHash, tokIssuer, tokSubject, tokRevoked)
	request(http.MethodPost, "/api/v1/logout", sessionA, http.Header{"X-Csrf-Token": {csrfA}}, http.StatusBadRequest)
	request(http.MethodPost, "/api/v1/logout", sessionA, http.Header{"Origin": {canonical}}, http.StatusBadRequest)
	request(http.MethodPost, "/api/v1/logout", sessionA, http.Header{"Origin": {"https://evil.example"}, "X-Csrf-Token": {csrfA}, "X-Forwarded-Host": {"evil.example"}, "X-Forwarded-Proto": {"https"}}, http.StatusForbidden)
	request(http.MethodPost, "/api/v1/logout", sessionA, http.Header{"Origin": {canonical}, "X-Csrf-Token": {csrf(sessionB)}}, http.StatusForbidden)
	request(http.MethodPost, "/api/v1/logout", sessionA, http.Header{"Origin": {canonical}, "X-Csrf-Token": {csrfA}, "Authorization": {"Bearer token"}}, http.StatusUnauthorized)
	request(http.MethodPost, "/api/v1/logout", nil, http.Header{"Authorization": {"Bearer token"}}, http.StatusUnauthorized)
	rec := request(http.MethodPost, "/api/v1/logout", sessionA, http.Header{"Origin": {canonical}, "X-Csrf-Token": {csrfA}}, http.StatusNoContent)
	cookies := rec.Result().Cookies()
	require(len(cookies) == 1 && cookies[0].Name == auth.SessionCookieName && cookies[0].MaxAge < 0, "logout cookies = %v", cookies)
	request(http.MethodGet, "/api/v1/session", sessionA, nil, http.StatusUnauthorized)

	activity := http.Header{"X-Moneyrows-Activity": {"1"}}
	now = base.Add(14 * time.Minute)
	request(http.MethodGet, "/api/v1/session", sessionB, activity, http.StatusOK)
	require(scalar("SELECT last_activity_at FROM browser_sessions") == base.UnixMilli(), "early activity was written")
	now = base.Add(15 * time.Minute)
	request(http.MethodGet, "/api/v1/session", sessionB, activity, http.StatusOK)
	require(scalar("SELECT last_activity_at FROM browser_sessions") == base.Add(15*time.Minute).UnixMilli(), "activity was not updated")
	now = base.Add(35 * time.Minute)
	request(http.MethodGet, "/api/v1/session", sessionB, nil, http.StatusOK)
	require(scalar("SELECT last_activity_at FROM browser_sessions") == base.Add(15*time.Minute).UnixMilli(), "passive request updated activity")
	providerDown.Store(true)
	request(http.MethodGet, "/api/v1/session", sessionB, nil, http.StatusOK)
	loginRec := request(http.MethodGet, "/auth/login?return_to=%2Fentry", nil, nil, http.StatusFound)
	require(strings.HasPrefix(loginRec.Header().Get("Location"), "/sign-in-failed"), "outage login did not fail safely to manual retry: %s", loginRec.Header().Get("Location"))
	must(db.Close())
	db, err = database.Open(t.Context(), dbPath)
	must(err)
	handler = newHandler()
	request(http.MethodGet, "/api/v1/session", sessionB, nil, http.StatusOK)
	bearerA := http.Header{"Authorization": {"Bearer " + tokA.Secret}}
	request(http.MethodGet, "/api/v1/categories", nil, bearerA, http.StatusOK)
	for _, badAuth := range []string{"", "Basic abc", "Bearer", "Bearer ", "Bearer a b"} {
		request(http.MethodGet, "/api/v1/categories", nil, http.Header{"Authorization": {badAuth}}, http.StatusUnauthorized)
	}
	request(http.MethodGet, "/api/v1/categories", nil, http.Header{"Authorization": {"Bearer " + tokA.Secret, "Bearer " + tokA.Secret}}, http.StatusUnauthorized)

	csrfB := csrf(sessionB)
	jsonHeaders := http.Header{"Origin": {canonical}, "X-Csrf-Token": {csrfB}, "Content-Type": {"application/json"}}
	request(http.MethodGet, "/api/v1/tokens", nil, nil, http.StatusUnauthorized)
	requestBody(http.MethodPost, "/api/v1/tokens", sessionB, http.Header{"Origin": {"https://evil.example"}, "X-Csrf-Token": {csrfB}, "Content-Type": {"application/json"}}, `{"name":"Second"}`, http.StatusForbidden)
	requestBody(http.MethodPost, "/api/v1/tokens", sessionB, http.Header{"Origin": {canonical}, "Content-Type": {"application/json"}}, `{"name":"Second"}`, http.StatusBadRequest)
	tokLongSentinel := "sentinel-token-name-" + strings.Repeat("x", 185)
	for _, tc := range []struct{ body, code string }{{`{"name":"   "}`, `"code":"required"`}, {`{"name":"` + tokLongSentinel + `"}`, `"code":"too_long"`}} {
		rec := requestBody(http.MethodPost, "/api/v1/tokens", sessionB, jsonHeaders, tc.body, http.StatusUnprocessableEntity)
		require(!strings.Contains(rec.Body.String(), tokLongSentinel) && strings.Contains(rec.Body.String(), tc.code), "token val = %s", rec.Body.String())
	}
	var tokB generated.CreatedAutomationToken
	must(json.NewDecoder(requestBody(http.MethodPost, "/api/v1/tokens", sessionB, jsonHeaders, `{"name":"Backup Sync"}`, http.StatusCreated).Body).Decode(&tokB))
	require(tokB.Id != tokA.Id && tokB.Secret != tokA.Secret && len(tokB.Secret) >= 43, "created token B = %+v", tokB)
	tokListRaw := request(http.MethodGet, "/api/v1/tokens", sessionB, nil, http.StatusOK).Body.String()
	require(!strings.Contains(tokListRaw, tokA.Secret) && !strings.Contains(tokListRaw, tokAHash) && !strings.Contains(tokListRaw, syntheticSubject) && !strings.Contains(tokListRaw, srv.URL), "token list leaked secret/identity: %s", tokListRaw)
	var tokList generated.AutomationTokenList
	must(json.Unmarshal([]byte(tokListRaw), &tokList))
	require(len(tokList.Tokens) == 2, "token list = %+v", tokList)
	request(http.MethodGet, "/api/v1/categories", sessionB, http.Header{"Authorization": {"Bearer token"}}, http.StatusUnauthorized)
	emptyCats := request(http.MethodGet, "/api/v1/categories", sessionB, nil, http.StatusOK)
	require(strings.TrimSpace(emptyCats.Body.String()) == `{"categories":[]}`, "empty categories = %s", emptyCats.Body.String())

	requestBody(http.MethodPost, "/api/v1/categories", sessionB, http.Header{"Origin": {"https://evil.example"}, "X-Csrf-Token": {csrfB}, "Content-Type": {"application/json"}}, `{"name":"Food","group":"expense"}`, http.StatusForbidden)
	requestBody(http.MethodPost, "/api/v1/categories", sessionB, http.Header{"Origin": {canonical}, "X-Csrf-Token": {csrfB}, "Content-Type": {"text/plain"}}, `{"name":"Food","group":"expense"}`, http.StatusUnsupportedMediaType)
	for _, bad := range []string{`{`, `[]`, "{\"name\":\"\xff\",\"group\":\"expense\"}", `{"name":"A","name":"B","group":"expense"}`, `{"name":"A","group":"expense","extra":1}`, `{"name":123,"group":"expense"}`, `{"name":null,"group":"expense"}`, `{"name":"A","group":"expense"}{}`} {
		requestBody(http.MethodPost, "/api/v1/categories", sessionB, jsonHeaders, bad, http.StatusBadRequest)
	}
	requestBody(http.MethodPost, "/api/v1/categories", sessionB, jsonHeaders, `{"name":"`+strings.Repeat("a", 70000)+`","group":"expense"}`, http.StatusRequestEntityTooLarge)

	sentinelName := "sentinel-invalid-group-value"
	valRec := requestBody(http.MethodPost, "/api/v1/categories", sessionB, jsonHeaders, `{"name":"`+strings.Repeat("a", 201)+`","group":"`+sentinelName+`"}`, http.StatusUnprocessableEntity)
	require(!strings.Contains(valRec.Body.String(), sentinelName) && strings.Contains(valRec.Body.String(), `"code":"validation_failed"`) && strings.Contains(valRec.Body.String(), `"code":"too_long"`) && strings.Contains(valRec.Body.String(), `"code":"invalid_group"`), "validation problem = %s", valRec.Body.String())

	createdRec := requestBody(http.MethodPost, "/api/v1/categories", sessionB, jsonHeaders, `{"name":"  Cafe\u0301  ","group":"expense"}`, http.StatusCreated)
	var createdCat map[string]any
	must(json.NewDecoder(createdRec.Body).Decode(&createdCat))
	require(len(createdCat) == 3 && createdCat["name"] == "Café" && createdCat["group"] == "expense" && createdCat["id"] != "", "created category = %v", createdCat)
	var alphaCat map[string]string
	must(json.NewDecoder(requestBody(http.MethodPost, "/api/v1/categories", sessionB, jsonHeaders, `{"name":"Alpha","group":"expense"}`, http.StatusCreated).Body).Decode(&alphaCat))
	archivedRec := requestBody(http.MethodPost, "/api/v1/categories", sessionB, jsonHeaders, `{"name":"Retired","group":"expense"}`, http.StatusCreated)
	var archivedCat map[string]string
	must(json.NewDecoder(archivedRec.Body).Decode(&archivedCat))
	_, err = db.Writer().ExecContext(t.Context(), "UPDATE categories SET archived_at = 1700000000000 WHERE id = ?", archivedCat["id"])
	must(err)

	dupRec := requestBody(http.MethodPost, "/api/v1/categories", sessionB, jsonHeaders, `{"name":" CAFÉ ","group":"expense"}`, http.StatusConflict)
	require(strings.Contains(dupRec.Body.String(), `"code":"category_exists"`), "active dup = %s", dupRec.Body.String())

	listRec := request(http.MethodGet, "/api/v1/categories", sessionB, nil, http.StatusOK)
	var listBody struct {
		Categories []map[string]any `json:"categories"`
	}
	must(json.NewDecoder(listRec.Body).Decode(&listBody))
	require(len(listBody.Categories) == 2 && listBody.Categories[0]["name"] == "Alpha" && listBody.Categories[1]["name"] == "Café", "active list = %v", listBody.Categories)
	for _, item := range listBody.Categories {
		require(len(item) == 3 && item["id"] != nil && item["name"] != nil && item["group"] != nil, "unexpected keys in category item: %v", item)
	}

	var fix struct {
		Submission               struct{ Key, Body string }
		ExpectedActiveCategories []struct{ ID, Name, Group string } `json:"expected_active_categories"`
		Cases                    []struct {
			Name, Method, Path, Auth, Body, Code string
			IdempotencyKey                       string `json:"idempotency_key"`
			ContentType                          string `json:"content_type"`
			Status                               int
		} `json:"cases"`
	}
	fixRaw, err := os.ReadFile(filepath.Join("..", "..", "api", "fixtures", "automation-categories.json"))
	must(err)
	must(json.Unmarshal(fixRaw, &fix))
	expCatID := createdCat["id"].(string)
	txKey := fix.Submission.Key
	txHeaders := http.Header{"Origin": {canonical}, "X-Csrf-Token": {csrfB}, "Content-Type": {"application/json"}, "Idempotency-Key": {txKey}}
	const escaped = `\uD83C\uDF55`
	txBody := strings.NewReplacer("{category_id}", expCatID, "{notes}", strings.Repeat(escaped, 4000)).Replace(fix.Submission.Body)
	bearerA.Set("Content-Type", "application/json")
	bearerA.Set("Idempotency-Key", strings.ToUpper(txKey))
	requestBody(http.MethodPost, "/api/v1/transactions", sessionB, http.Header{"Origin": {canonical}, "Content-Type": {"application/json"}, "Idempotency-Key": {txKey}}, txBody, http.StatusBadRequest)
	requestBody(http.MethodPost, "/api/v1/transactions", sessionB, http.Header{"Origin": {"https://evil.example"}, "X-Csrf-Token": {csrfB}, "Content-Type": {"application/json"}, "Idempotency-Key": {txKey}}, txBody, http.StatusForbidden)
	requestBody(http.MethodPost, "/api/v1/transactions", sessionB, jsonHeaders, txBody, http.StatusBadRequest)
	requestBody(http.MethodPost, "/api/v1/transactions", sessionB, http.Header{"Origin": {canonical}, "X-Csrf-Token": {csrfB}, "Content-Type": {"application/json"}, "Idempotency-Key": {"11111111-1111-1111-8111-111111111111"}}, txBody, http.StatusBadRequest)
	for _, bad := range []string{`{"type":"expense","type":"expense"}`, `{"type":"expense","extra":1}`, `{"type":"expense","amount_cents":"1250"}`, `{"type":"expense","amount_cents":12.5}`, `{"type":"expense","amount_cents":1e2}`, `{"type":"expense","amount_cents":null}`, `{"type":"expense","counterparty_name":"\uD800"}`, `{"type":"expense"}{}`} {
		requestBody(http.MethodPost, "/api/v1/transactions", nil, bearerA, bad, http.StatusBadRequest)
	}
	oversized := requestBody(http.MethodPost, "/api/v1/transactions", nil, bearerA, `{"notes":"`+strings.Repeat("a", 70000)+`"}`, http.StatusRequestEntityTooLarge)
	require(strings.Contains(oversized.Body.String(), `"code":"payload_too_large"`), "oversized problem = %s", oversized.Body.String())
	txSentinel := "sentinel-tx-secret-value"
	txValRec := requestBody(http.MethodPost, "/api/v1/transactions", sessionB, txHeaders, `{"type":"expense","amount_cents":999999999999999999999,"currency":"USD","transaction_date":"2026-02-29","category_id":"`+archivedCat["id"]+`","counterparty_name":"`+txSentinel+`"}`, http.StatusUnprocessableEntity)
	require(!strings.Contains(txValRec.Body.String(), txSentinel) && strings.Contains(txValRec.Body.String(), `"code":"validation_failed"`) && strings.Contains(txValRec.Body.String(), `"errors":[`), "tx validation problem = %s", txValRec.Body.String())
	const missingID = "33333333-3333-4333-8333-333333333333"
	for _, tc := range []struct{ from, to, field, code string }{
		{`"expense"`, `"income"`, "category_id", "invalid_category"},
		{expCatID, archivedCat["id"], "category_id", "invalid_category"},
		{expCatID, missingID, "category_id", "invalid_category"},
		{`"transaction_date":"2026-01-15",`, "", "transaction_date", "required"},
		{"2026-01-15", "1899-12-31", "transaction_date", "out_of_range"},
		{"2026-01-15", "2101-01-01", "transaction_date", "out_of_range"},
		{"EUR", "USD", "currency", "invalid_currency"},
		{"1250", "0", "amount_cents", "out_of_range"},
		{`"counterparty_name":"Corner Market",`, "", "counterparty_name", "required"},
		{"Corner Market", strings.Repeat(escaped, 201), "counterparty_name", "too_long"},
		{escaped, escaped + escaped, "notes", "too_long"},
	} {
		bad := strings.Replace(txBody, tc.from, tc.to, 1)
		rec := requestBody(http.MethodPost, "/api/v1/transactions", nil, bearerA, bad, http.StatusUnprocessableEntity)
		var problem generated.Problem
		decoder := json.NewDecoder(rec.Body)
		decoder.DisallowUnknownFields()
		must(decoder.Decode(&problem))
		require(problem.Code == "validation_failed" && problem.Status == rec.Code && problem.Title == http.StatusText(rec.Code) && problem.Type == "about:blank" && problem.CategoryId == nil &&
			problem.Errors != nil && len(*problem.Errors) == 1 && (*problem.Errors)[0] == (generated.FieldError{Field: tc.field, Code: tc.code}), "%s problem = %+v", tc.field, problem)
	}

	txCreateRec := requestBody(http.MethodPost, "/api/v1/transactions", nil, bearerA, txBody, http.StatusCreated)
	var createdTx map[string]any
	must(json.NewDecoder(txCreateRec.Body).Decode(&createdTx))
	createdID, _ := createdTx["id"].(string)
	require(len(createdTx) == 1 && createdID != "" && txCreateRec.Header().Get("Content-Type") == "application/json", "created tx = %v", createdTx)
	txReplayRec := requestBody(http.MethodPost, "/api/v1/transactions", sessionB, txHeaders, txBody, http.StatusOK)
	var replayedTx map[string]any
	must(json.NewDecoder(txReplayRec.Body).Decode(&replayedTx))
	require(len(replayedTx) == 1 && replayedTx["id"] == createdTx["id"], "replayed tx = %v", replayedTx)

	request(http.MethodGet, "/api/v1/entry-suggestions", nil, nil, http.StatusUnauthorized)
	request(http.MethodGet, "/api/v1/entry-suggestions", sessionB, http.Header{"Authorization": {"Bearer token"}}, http.StatusUnauthorized)
	sugRec := request(http.MethodGet, "/api/v1/entry-suggestions", sessionB, nil, http.StatusOK)
	var sug generated.EntrySuggestions
	must(json.NewDecoder(sugRec.Body).Decode(&sug))
	require(len(sug.Counterparties) == 1 && sug.Counterparties[0].Name == "Corner Market" && len(sug.RecentCounterpartyIds) == 1 && sug.RecentCounterpartyIds[0] == sug.Counterparties[0].Id && len(sug.RecentCategoryIds.Expense) == 1 && sug.RecentCategoryIds.Expense[0] == expCatID && len(sug.RecentCategoryIds.Income) == 0 && len(sug.RecentCategoryIds.Investment) == 0, "entry suggestions = %+v", sug)

	cpID := sug.Counterparties[0].Id
	idTxHeaders := http.Header{"Origin": {canonical}, "X-Csrf-Token": {csrfB}, "Content-Type": {"application/json"}, "Idempotency-Key": {"22222222-2222-4222-8222-222222222222"}}
	idBody := `{"type":"expense","amount_cents":500,"currency":"EUR","transaction_date":"2026-01-16","category_id":"` + expCatID + `","counterparty_id":"` + cpID + `"}`
	requestBody(http.MethodPost, "/api/v1/transactions", sessionB, idTxHeaders, strings.Replace(idBody, `"}`, `","counterparty_name":""}`, 1), http.StatusBadRequest)
	missingBody := strings.Replace(idBody, cpID, missingID, 1)
	missRec := requestBody(http.MethodPost, "/api/v1/transactions", sessionB, idTxHeaders, missingBody, http.StatusUnprocessableEntity)
	require(strings.Contains(missRec.Body.String(), `"code":"invalid_counterparty"`), "missing cp = %s", missRec.Body.String())
	idCreateRec := requestBody(http.MethodPost, "/api/v1/transactions", sessionB, idTxHeaders, idBody, http.StatusCreated)
	var idTx, idReplayed generated.CreatedTransaction
	must(json.NewDecoder(idCreateRec.Body).Decode(&idTx))
	must(json.NewDecoder(requestBody(http.MethodPost, "/api/v1/transactions", sessionB, idTxHeaders, idBody, http.StatusOK).Body).Decode(&idReplayed))
	require(idTx.Id != "" && idReplayed.Id == idTx.Id, "id replay = %+v vs %+v", idReplayed, idTx)
	requestBody(http.MethodPost, "/api/v1/transactions", sessionB, txHeaders, strings.Replace(txBody, `"counterparty_name":"Corner Market"`, `"counterparty_id":"`+cpID+`"`, 1), http.StatusConflict)

	listAfterRec := request(http.MethodGet, "/api/v1/categories", sessionB, nil, http.StatusOK)
	listAfterRaw := listAfterRec.Body.String()
	var listAfter generated.ActiveCategoryList
	must(json.Unmarshal([]byte(listAfterRaw), &listAfter))
	require(len(listAfter.Categories) == 2 && listAfter.Categories[0].Name == "Alpha" && listAfter.Categories[1].Name == "Café", "categories order changed: %+v", listAfter.Categories)
	request(http.MethodPost, "/api/v1/tokens/not-a-uuid/revoke", sessionB, jsonHeaders, http.StatusBadRequest)
	request(http.MethodPost, "/api/v1/tokens/44444444-4444-4444-8444-444444444444/revoke", sessionB, jsonHeaders, http.StatusNotFound)
	request(http.MethodPost, "/api/v1/tokens/"+tokA.Id+"/revoke", sessionB, http.Header{"Origin": {"https://evil.example"}, "X-Csrf-Token": {csrfB}}, http.StatusForbidden)
	request(http.MethodPost, "/api/v1/tokens/"+tokA.Id+"/revoke", sessionB, jsonHeaders, http.StatusNoContent)
	must(db.Writer().QueryRowContext(t.Context(), "SELECT secret_hash, issuer, subject, revoked_at FROM automation_tokens WHERE id = ?", tokA.Id).Scan(&storedHash, &tokIssuer, &tokSubject, &tokRevoked))
	firstRevokedAt := tokRevoked.Int64
	require(!storedHash.Valid && tokIssuer == srv.URL && tokSubject == syntheticSubject && tokRevoked.Valid, "revoked token A row = %v %q %q %v", storedHash, tokIssuer, tokSubject, tokRevoked)
	now = now.Add(time.Minute)
	request(http.MethodPost, "/api/v1/tokens/"+tokA.Id+"/revoke", sessionB, jsonHeaders, http.StatusNoContent)
	must(db.Writer().QueryRowContext(t.Context(), "SELECT revoked_at FROM automation_tokens WHERE id = ?", tokA.Id).Scan(&tokRevoked))
	require(tokRevoked.Valid && tokRevoked.Int64 == firstRevokedAt, "re-revoke changed revoked_at: %d vs %d", tokRevoked.Int64, firstRevokedAt)
	var afterRevoke generated.AutomationTokenList
	must(json.NewDecoder(request(http.MethodGet, "/api/v1/tokens", sessionB, nil, http.StatusOK).Body).Decode(&afterRevoke))
	require(afterRevoke.Tokens[0].Id == tokB.Id && afterRevoke.Tokens[0].RevokedAt == nil && afterRevoke.Tokens[1].Id == tokA.Id && afterRevoke.Tokens[1].Name == "Home Script" && afterRevoke.Tokens[1].RevokedAt != nil, "tokens after revoke = %+v", afterRevoke)

	rep := strings.NewReplacer("{alpha_id}", alphaCat["id"], "{cafe_id}", expCatID, "{token_id}", tokB.Id, "{category_id}", expCatID, "{transaction_id}", idTx.Id,
		"{key}", txKey, "{submission}", txBody, "{changed}", strings.Replace(txBody, "1250", "1300", 1),
		"{id_key}", idTxHeaders.Get("Idempotency-Key"), "{selected}", idBody, "{missing}", missingBody)
	for _, tc := range fix.Cases {
		hdr := http.Header{}
		if tc.Body != "" {
			hdr.Set("Content-Type", "application/json")
		}
		if tc.IdempotencyKey != "" {
			hdr.Set("Idempotency-Key", rep.Replace(tc.IdempotencyKey))
		}
		var ck *http.Cookie
		switch tc.Auth {
		case "bearer":
			hdr.Set("Authorization", "Bearer "+tokB.Secret)
		case "invalid_bearer":
			hdr.Set("Authorization", "Bearer mr_invalid_fixture_secret")
		case "revoked_bearer":
			hdr.Set("Authorization", "Bearer "+tokA.Secret)
		case "mixed":
			hdr.Set("Authorization", "Bearer "+tokB.Secret)
			ck = sessionB
		}
		rec := requestBody(tc.Method, rep.Replace(tc.Path), ck, hdr, rep.Replace(tc.Body), tc.Status)
		var payload map[string]any
		must(json.Unmarshal(rec.Body.Bytes(), &payload))
		if tc.Status >= 400 {
			require(len(payload) == 4 && payload["title"] == http.StatusText(tc.Status) && payload["code"] == tc.Code && payload["status"] == float64(tc.Status) && payload["type"] == "about:blank", "%s problem = %v", tc.Name, payload)
			continue
		}
		if tc.Method == http.MethodPost {
			require(len(payload) == 1 && payload["id"] == createdID && rec.Header().Get("Content-Type") == tc.ContentType, "%s replay = %v", tc.Name, payload)
			continue
		}
		items, _ := payload["categories"].([]any)
		require(rec.Header().Get("Content-Type") == tc.ContentType && rec.Header().Get("Cache-Control") == "no-store" && len(payload) == 1 && len(items) == len(fix.ExpectedActiveCategories), "%s body = %s", tc.Name, rec.Body.String())
		for i, want := range fix.ExpectedActiveCategories {
			item, _ := items[i].(map[string]any)
			require(len(item) == 3 && item["id"] == rep.Replace(want.ID) && item["name"] == want.Name && item["group"] == want.Group, "%s item[%d] = %v", tc.Name, i, item)
		}
	}

	request(http.MethodGet, "/api/v1/transactions", nil, nil, http.StatusUnauthorized)
	request(http.MethodGet, "/api/v1/transactions", nil, http.Header{"Authorization": {"Bearer token"}}, http.StatusUnauthorized)
	request(http.MethodGet, "/api/v1/transactions", sessionB, http.Header{"Authorization": {"Bearer token"}}, http.StatusUnauthorized)
	request(http.MethodGet, "/api/v1/transactions", sessionB, http.Header{"X-Moneyrows-Activity": {"2"}}, http.StatusBadRequest)
	for _, badQuery := range []string{"?unknown=1", "?page=1&page=2", "?page=abc", "?page_size=1.5"} {
		request(http.MethodGet, "/api/v1/transactions"+badQuery, sessionB, nil, http.StatusBadRequest)
	}
	for _, invQuery := range []string{"?page=0", "?sort_by=secret-col"} {
		invRec := request(http.MethodGet, "/api/v1/transactions"+invQuery, sessionB, nil, http.StatusUnprocessableEntity)
		require(!strings.Contains(invRec.Body.String(), "secret-col"), "leaked query param: %s", invRec.Body.String())
	}
	txListRec := request(http.MethodGet, "/api/v1/transactions?page_size=1&page=1", sessionB, nil, http.StatusOK)
	txListRaw := txListRec.Body.String()
	var txPage1 generated.TransactionList
	must(json.Unmarshal([]byte(txListRaw), &txPage1))
	require(txPage1.TotalCount == 2 && len(txPage1.Transactions) == 1 && txPage1.Transactions[0].Id == idTx.Id && txPage1.Transactions[0].TransactionDate == "2026-01-16" && txPage1.Transactions[0].Etag == `"1"` && !txPage1.Transactions[0].CategoryArchived && strings.Contains(txListRaw, `Z"`), "tx page 1 = %+v", txPage1)
	txRangeRec := request(http.MethodGet, "/api/v1/transactions?date_from=2026-01-15&date_to=2026-01-15", sessionB, nil, http.StatusOK)
	var txRange generated.TransactionList
	must(json.NewDecoder(txRangeRec.Body).Decode(&txRange))
	require(txRange.TotalCount == 1 && len(txRange.Transactions) == 1 && txRange.Transactions[0].Id == createdTx["id"].(string), "tx range = %+v", txRange)
	txEmptyRec := request(http.MethodGet, "/api/v1/transactions?date_from=2020-01-01&date_to=2020-12-31", sessionB, nil, http.StatusOK)
	require(strings.Contains(txEmptyRec.Body.String(), `"transactions":[]`), "empty tx list = %s", txEmptyRec.Body.String())

	request(http.MethodGet, "/api/v1/dashboard?today=2026-01-16", nil, nil, http.StatusUnauthorized)
	request(http.MethodGet, "/api/v1/dashboard?today=2026-01-16", sessionB, http.Header{"Authorization": {"Bearer token"}}, http.StatusUnauthorized)
	request(http.MethodGet, "/api/v1/dashboard?today=2026-01-16", sessionB, http.Header{"X-Moneyrows-Activity": {"2"}}, http.StatusBadRequest)
	for _, badQuery := range []string{"?today=2026-01-16&extra=1", "?today=2026-01-15&today=2026-01-16", "?today="} {
		request(http.MethodGet, "/api/v1/dashboard"+badQuery, sessionB, nil, http.StatusBadRequest)
	}
	for _, invQuery := range []string{"", "?today=secret-date"} {
		invRec := request(http.MethodGet, "/api/v1/dashboard"+invQuery, sessionB, nil, http.StatusUnprocessableEntity)
		require(!strings.Contains(invRec.Body.String(), "secret-date") && strings.Contains(invRec.Body.String(), `"code":"validation_failed"`), "dash validation = %s", invRec.Body.String())
	}
	dashRec := request(http.MethodGet, "/api/v1/dashboard?today=2026-01-16", sessionB, nil, http.StatusOK)
	dashRaw := dashRec.Body.String()
	var dash generated.DashboardSummary
	must(json.Unmarshal([]byte(dashRaw), &dash))
	require(dash.HistoryState == generated.DashboardHistoryStateActive && dash.Currency == generated.DashboardSummaryCurrencyEUR &&
		dash.MonthToDate.StartDate == "2026-01-15" && dash.MonthToDate.EndDate == "2026-01-16" &&
		dash.MonthToDate.NetExpensesCents == 1750 && dash.MonthToDate.SavingsCents == -1750 &&
		dash.MonthToDate.SavingsRateBps == nil && dash.MonthToDate.SavingsRateUnavailableReason != nil &&
		*dash.MonthToDate.SavingsRateUnavailableReason == generated.ZeroDenominator &&
		dash.Monthly.CompleteMonthCount == 0 && dash.Monthly.AverageIncomeCents == nil && dash.Monthly.AverageNetExpensesCents == nil &&
		len(dash.Monthly.Months) == 1 && dash.Monthly.Months[0].Month == "2026-01" && !dash.Monthly.Months[0].Complete &&
		dash.Monthly.Months[0].NetExpensesCents == 1750 && dash.Monthly.Months[0].CumulativeSavingsCents == -1750 &&
		strings.Contains(dashRaw, `"savings_rate_bps":null`) && strings.Contains(dashRaw, `"average_income_cents":null`), "active dash = %s", dashRaw)

	request(http.MethodGet, "/api/v1/reports?today=2026-01-16&period=this_month", nil, nil, http.StatusUnauthorized)
	request(http.MethodGet, "/api/v1/reports?today=2026-01-16&period=this_month", sessionB, http.Header{"Authorization": {"Bearer token"}}, http.StatusUnauthorized)
	request(http.MethodGet, "/api/v1/reports?today=2026-01-16&period=this_month", sessionB, http.Header{"X-Moneyrows-Activity": {"2"}}, http.StatusBadRequest)
	for _, bad := range []string{"?today=2026-01-16&period=this_month&extra=1", "?today=2026-01-16&period=this_month&period=all_time", "?today=2026-01-16&period=", "?today=2026-01-16&period=this_month&start_date=2026-01-01"} {
		request(http.MethodGet, "/api/v1/reports"+bad, sessionB, nil, http.StatusBadRequest)
	}
	for _, inv := range [][2]string{{"?today=2026-01-16", `"required"`}, {"?today=2026-01-16&period=secret-p", `"invalid_period"`}, {"?today=2026-01-16&period=custom&start_date=2026-02-01&end_date=2026-01-01", `"invalid_range"`}} {
		invRec := request(http.MethodGet, "/api/v1/reports"+inv[0], sessionB, nil, http.StatusUnprocessableEntity)
		require(!strings.Contains(invRec.Body.String(), "secret-p") && strings.Contains(invRec.Body.String(), `"code":"validation_failed"`) && strings.Contains(invRec.Body.String(), inv[1]), "report validation = %s", invRec.Body.String())
	}
	repRec := request(http.MethodGet, "/api/v1/reports?today=2026-01-16&period=this_month", sessionB, nil, http.StatusOK)
	repRaw := repRec.Body.String()
	var report generated.PeriodReport
	must(json.Unmarshal([]byte(repRaw), &report))
	require(report.State == generated.ReportStateActive && report.Period == generated.ThisMonth &&
		report.StartDate != nil && *report.StartDate == "2026-01-15" && report.EndDate != nil && *report.EndDate == "2026-01-16" &&
		report.Totals.GrossExpensesCents == 1750 && report.Totals.RefundsCents == 0 && report.Totals.NetExpensesCents == 1750 &&
		report.Totals.SavingsRateBps == nil && report.Totals.NetExpensesRateBps == nil &&
		report.Averages.CompleteMonthCount == 0 && report.Averages.IncomeCents == nil && len(report.Months) == 1 &&
		strings.Contains(repRaw, `"net_expenses_rate_bps":null`), "active report = %s", repRaw)
	noOvRec := request(http.MethodGet, "/api/v1/reports?today=2026-01-16&period=last_year", sessionB, nil, http.StatusOK)
	require(strings.Contains(noOvRec.Body.String(), `"state":"no_overlap"`) && strings.Contains(noOvRec.Body.String(), `"start_date":null`) && strings.Contains(noOvRec.Body.String(), `"months":[]`), "no_overlap report = %s", noOvRec.Body.String())

	withMatch := func(etag string) http.Header { h := jsonHeaders.Clone(); h.Set("If-Match", etag); return h }
	request(http.MethodGet, "/api/v1/transactions/trash", nil, nil, http.StatusUnauthorized)
	request(http.MethodGet, "/api/v1/transactions/trash", sessionB, http.Header{"Authorization": {"Bearer token"}}, http.StatusUnauthorized)
	for _, bad := range []string{"?unknown=1", "?date_from=2026-01-01", "?sort_by=amount_cents"} {
		request(http.MethodGet, "/api/v1/transactions/trash"+bad, sessionB, nil, http.StatusBadRequest)
	}
	request(http.MethodGet, "/api/v1/transactions/trash?page=0", sessionB, nil, http.StatusUnprocessableEntity)
	require(strings.Contains(request(http.MethodGet, "/api/v1/transactions/trash", sessionB, nil, http.StatusOK).Body.String(), `"transactions":[]`), "expected empty trash")

	editPath := "/api/v1/transactions/" + idTx.Id
	trashURL, restoreURL := editPath+"/trash", editPath+"/restore"
	request(http.MethodPost, trashURL, nil, withMatch(`"1"`), http.StatusUnauthorized)
	request(http.MethodPost, trashURL, sessionB, http.Header{"Origin": {"https://evil.example"}, "X-Csrf-Token": {csrfB}, "If-Match": {`"1"`}}, http.StatusForbidden)
	for _, badID := range []string{"not-a-uuid", "AAAAAAAA-AAAA-4AAA-8AAA-AAAAAAAAAAAA"} {
		request(http.MethodPost, "/api/v1/transactions/"+badID+"/trash", sessionB, withMatch(`"1"`), http.StatusBadRequest)
	}
	request(http.MethodPost, trashURL, sessionB, http.Header{"Origin": {canonical}, "X-Csrf-Token": {csrfB}, "If-Match": {`"1"`, `"2"`}}, http.StatusBadRequest)
	missPre := request(http.MethodPost, trashURL, sessionB, jsonHeaders, http.StatusPreconditionRequired)
	require(strings.Contains(missPre.Body.String(), `"code":"precondition_required"`), "missing if-match = %s", missPre.Body.String())
	request(http.MethodPost, "/api/v1/transactions/44444444-4444-4444-8444-444444444444/trash", sessionB, withMatch(`"1"`), http.StatusNotFound)
	for _, stale := range []string{"*", "1", `"1", "2"`, `W/"1"`, `"99"`} {
		stalePre := request(http.MethodPost, trashURL, sessionB, withMatch(stale), http.StatusPreconditionFailed)
		require(strings.Contains(stalePre.Body.String(), `"code":"precondition_failed"`), "stale if-match %s = %s", stale, stalePre.Body.String())
	}

	deletedAt := now.Add(time.Minute)
	now = deletedAt
	trashedRec := request(http.MethodPost, trashURL, sessionB, withMatch(`"1"`), http.StatusNoContent)
	require(trashedRec.Header().Get("ETag") == `"2"` && trashedRec.Body.Len() == 0, "trashed headers/body = %v / %q", trashedRec.Header(), trashedRec.Body.String())
	request(http.MethodGet, editPath, sessionB, nil, http.StatusNotFound)
	requestBody(http.MethodPut, editPath, sessionB, withMatch(`"2"`), idBody, http.StatusNotFound)
	request(http.MethodPost, trashURL, sessionB, withMatch(`"1"`), http.StatusPreconditionFailed)
	dupTrash := request(http.MethodPost, trashURL, sessionB, withMatch(`"2"`), http.StatusConflict)
	require(strings.Contains(dupTrash.Body.String(), `"code":"transaction_trashed"`), "dup trash = %s", dupTrash.Body.String())

	trashListRec := request(http.MethodGet, "/api/v1/transactions/trash?page=1&page_size=10", sessionB, nil, http.StatusOK)
	var trashList generated.TransactionList
	must(json.NewDecoder(trashListRec.Body).Decode(&trashList))
	require(trashList.TotalCount == 1 && len(trashList.Transactions) == 1 && trashList.Transactions[0].Id == idTx.Id && trashList.Transactions[0].Etag == `"2"` &&
		trashList.Transactions[0].DeletedAt != nil && trashList.Transactions[0].DeletedAt.Equal(deletedAt) && trashList.Transactions[0].UpdatedAt.Equal(trashList.Transactions[0].CreatedAt), "trash list = %+v", trashList)
	var activeWhileTrashed generated.TransactionList
	must(json.NewDecoder(request(http.MethodGet, "/api/v1/transactions", sessionB, nil, http.StatusOK).Body).Decode(&activeWhileTrashed))
	require(activeWhileTrashed.TotalCount == 1 && activeWhileTrashed.Transactions[0].Id == createdTx["id"].(string), "active while trashed = %+v", activeWhileTrashed)

	archBody := requestBody(http.MethodPost, "/api/v1/categories", sessionB, jsonHeaders, `{"name":" retired ","group":"expense"}`, http.StatusConflict).Body.String()
	require(strings.Contains(archBody, `"code":"category_archived"`) && strings.Contains(archBody, archivedCat["id"]), "archived dup = %s", archBody)
	request(http.MethodGet, "/api/v1/references", nil, nil, http.StatusUnauthorized)
	request(http.MethodGet, "/api/v1/references", sessionB, http.Header{"Authorization": {"Bearer token"}}, http.StatusUnauthorized)
	var refs generated.ReferenceDirectories
	must(json.NewDecoder(request(http.MethodGet, "/api/v1/references", sessionB, nil, http.StatusOK).Body).Decode(&refs))
	require(len(refs.Categories) == 3 && len(refs.Counterparties) == 1, "refs = %+v", refs)
	alphaRef, cafeRef, retiredRef, cpRef := refs.Categories[0], refs.Categories[1], refs.Categories[2], refs.Counterparties[0]
	require(alphaRef.Name == "Alpha" && cafeRef.Name == "Café" && retiredRef.Name == "Retired" && cafeRef.InUse && retiredRef.ArchivedAt != nil && !alphaRef.InUse, "cats = %+v", refs.Categories)
	catURL, cpURL := "/api/v1/references/categories/", "/api/v1/references/counterparties/"
	requestBody(http.MethodPatch, catURL+cafeRef.Id, sessionB, jsonHeaders, `{"name":"Coffee"}`, http.StatusPreconditionRequired)
	requestBody(http.MethodPatch, catURL+cafeRef.Id, sessionB, withMatch(`"stale"`), `{"name":"Coffee"}`, http.StatusPreconditionFailed)
	requestBody(http.MethodPatch, catURL+"not-a-uuid", sessionB, withMatch(cafeRef.Etag), `{"name":"Coffee"}`, http.StatusBadRequest)
	requestBody(http.MethodPatch, catURL+"44444444-4444-4444-8444-444444444444", sessionB, withMatch(cafeRef.Etag), `{"name":"Coffee"}`, http.StatusNotFound)
	for _, bad := range []string{`{}`, `{"name":"Coffee","group":"income"}`, `{"archived":"true"}`} {
		requestBody(http.MethodPatch, catURL+cafeRef.Id, sessionB, withMatch(cafeRef.Etag), bad, http.StatusBadRequest)
	}
	var renCat, archUpdated, renCP generated.ManagedReference
	renCatRec := requestBody(http.MethodPatch, catURL+cafeRef.Id, sessionB, withMatch(cafeRef.Etag), `{"name":"Coffee"}`, http.StatusOK)
	must(json.NewDecoder(renCatRec.Body).Decode(&renCat))
	must(json.NewDecoder(requestBody(http.MethodPatch, catURL+renCat.Id, sessionB, withMatch(renCat.Etag), `{"archived":true}`, http.StatusOK).Body).Decode(&archUpdated))
	require(renCat.Name == "Coffee" && renCatRec.Header().Get("ETag") == renCat.Etag && archUpdated.ArchivedAt != nil && archUpdated.Etag != renCat.Etag, "cat update = %+v / %+v", renCat, archUpdated)
	requestBody(http.MethodDelete, catURL+archUpdated.Id, sessionB, jsonHeaders, "", http.StatusPreconditionRequired)
	require(strings.Contains(requestBody(http.MethodDelete, catURL+archUpdated.Id, sessionB, withMatch(archUpdated.Etag), "", http.StatusConflict).Body.String(), `"code":"category_in_use"`), "in-use cat")
	requestBody(http.MethodDelete, catURL+alphaRef.Id, sessionB, withMatch(alphaRef.Etag), "", http.StatusNoContent)
	requestBody(http.MethodPatch, cpURL+cpRef.Id, sessionB, withMatch(`"stale"`), `{"name":"Corner Grocer"}`, http.StatusPreconditionFailed)
	requestBody(http.MethodPatch, cpURL+cpRef.Id, sessionB, withMatch(cpRef.Etag), `{"archived":true}`, http.StatusBadRequest)
	renCPRec := requestBody(http.MethodPatch, cpURL+cpRef.Id, sessionB, withMatch(cpRef.Etag), `{"name":"Corner Grocer"}`, http.StatusOK)
	must(json.NewDecoder(renCPRec.Body).Decode(&renCP))
	require(renCP.Name == "Corner Grocer" && renCPRec.Header().Get("ETag") == renCP.Etag, "cp = %+v", renCP)
	require(strings.Contains(requestBody(http.MethodDelete, cpURL+renCP.Id, sessionB, withMatch(renCP.Etag), "", http.StatusConflict).Body.String(), `"code":"counterparty_in_use"`), "in-use cp")

	now = now.Add(time.Minute)
	request(http.MethodPost, restoreURL, sessionB, jsonHeaders, http.StatusPreconditionRequired)
	request(http.MethodPost, restoreURL, sessionB, withMatch(`"1"`), http.StatusPreconditionFailed)
	restoredRec := request(http.MethodPost, restoreURL, sessionB, withMatch(`"2"`), http.StatusNoContent)
	require(restoredRec.Header().Get("ETag") == `"3"` && restoredRec.Body.Len() == 0, "restored headers/body = %v / %q", restoredRec.Header(), restoredRec.Body.String())
	activeAfterRec := request(http.MethodGet, "/api/v1/transactions?page_size=1&page=1", sessionB, nil, http.StatusOK)
	activeAfterRaw := activeAfterRec.Body.String()
	var activeAfter generated.TransactionList
	must(json.Unmarshal([]byte(activeAfterRaw), &activeAfter))
	require(activeAfter.TotalCount == 2 && activeAfter.Transactions[0].Id == idTx.Id && activeAfter.Transactions[0].Etag == `"3"` &&
		activeAfter.Transactions[0].CategoryArchived && activeAfter.Transactions[0].CategoryName == "Coffee" &&
		activeAfter.Transactions[0].CounterpartyName == "Corner Grocer" && activeAfter.Transactions[0].DeletedAt == nil &&
		!strings.Contains(activeAfterRaw, `"deleted_at"`) && activeAfter.Transactions[0].UpdatedAt.Equal(activeAfter.Transactions[0].CreatedAt), "active after restore = %+v", activeAfter)
	require(strings.Contains(request(http.MethodGet, "/api/v1/transactions/trash", sessionB, nil, http.StatusOK).Body.String(), `"transactions":[]`), "trash not empty after restore")
	request(http.MethodPost, trashURL, sessionB, withMatch(`"1"`), http.StatusPreconditionFailed)
	dupRestore := request(http.MethodPost, restoreURL, sessionB, withMatch(`"3"`), http.StatusConflict)
	require(strings.Contains(dupRestore.Body.String(), `"code":"transaction_not_trashed"`), "dup restore = %s", dupRestore.Body.String())

	request(http.MethodGet, editPath, nil, nil, http.StatusUnauthorized)
	request(http.MethodGet, editPath, sessionB, http.Header{"Authorization": {"Bearer token"}}, http.StatusUnauthorized)
	request(http.MethodGet, "/api/v1/transactions/not-a-uuid", sessionB, nil, http.StatusBadRequest)
	require(strings.Contains(request(http.MethodGet, "/api/v1/transactions/99999999-9999-4999-8999-999999999999", sessionB, nil, http.StatusNotFound).Body.String(), `"code":"not_found"`), "404 code")
	getRec := request(http.MethodGet, editPath, sessionB, nil, http.StatusOK)
	var gotTx, updatedTx generated.Transaction
	must(json.NewDecoder(getRec.Body).Decode(&gotTx))
	require(getRec.Header().Get("ETag") == `"3"` && gotTx.Etag == `"3"` && gotTx.Id == idTx.Id, "get tx = %q %+v", getRec.Header().Get("ETag"), gotTx)
	requestBody(http.MethodPut, editPath, sessionB, http.Header{"Origin": {"https://evil.example"}, "X-Csrf-Token": {csrfB}, "Content-Type": {"application/json"}, "If-Match": {`"3"`}}, idBody, http.StatusForbidden)
	requestBody(http.MethodPut, editPath, sessionB, http.Header{"Authorization": {"Bearer token"}, "Origin": {canonical}, "X-Csrf-Token": {csrfB}, "Content-Type": {"application/json"}, "If-Match": {`"3"`}}, idBody, http.StatusUnauthorized)
	requestBody(http.MethodPut, editPath, sessionB, jsonHeaders, idBody, http.StatusPreconditionRequired)
	requestBody(http.MethodPut, editPath, sessionB, withMatch(`"1"`), idBody, http.StatusPreconditionFailed)
	requestBody(http.MethodPut, editPath, sessionB, withMatch("*"), idBody, http.StatusPreconditionFailed)
	requestBody(http.MethodPut, "/api/v1/transactions/not-a-uuid", sessionB, withMatch(`"3"`), idBody, http.StatusBadRequest)
	requestBody(http.MethodPut, "/api/v1/transactions/99999999-9999-4999-8999-999999999999", sessionB, withMatch(`"3"`), idBody, http.StatusNotFound)
	editSentinel := "sentinel-edit-secret-value"
	editValRec := requestBody(http.MethodPut, editPath, sessionB, withMatch(`"3"`), `{"type":"expense","amount_cents":500,"currency":"EUR","transaction_date":"2026-01-16","category_id":"`+archivedCat["id"]+`","counterparty_name":"`+editSentinel+`"}`, http.StatusUnprocessableEntity)
	require(!strings.Contains(editValRec.Body.String(), editSentinel) && strings.Contains(editValRec.Body.String(), `"code":"invalid_category"`), "edit 422 = %s", editValRec.Body.String())
	now = now.Add(time.Minute)
	updatedBody := `{"type":"refund","amount_cents":750,"currency":"EUR","transaction_date":"2025-12-31","category_id":"` + expCatID + `","counterparty_name":"Updated Shop","notes":"Fixed note"}`
	updatedRec := requestBody(http.MethodPut, editPath, sessionB, withMatch(`"3"`), updatedBody, http.StatusOK)
	must(json.NewDecoder(updatedRec.Body).Decode(&updatedTx))
	require(updatedRec.Header().Get("ETag") == `"4"` && updatedTx.Etag == `"4"` && updatedTx.Type == generated.TransactionType("refund") && updatedTx.AmountCents == 750 &&
		updatedTx.TransactionDate == "2025-12-31" && updatedTx.CategoryArchived && updatedTx.CounterpartyName == "Updated Shop" && updatedTx.Notes == "Fixed note" &&
		updatedTx.CreatedAt.Equal(gotTx.CreatedAt) && updatedTx.UpdatedAt.After(gotTx.UpdatedAt), "updated tx = %+v", updatedTx)
	require(strings.Contains(requestBody(http.MethodPut, editPath, sessionB, withMatch(`"3"`), updatedBody, http.StatusPreconditionFailed).Body.String(), `"code":"precondition_failed"`), "412 code")

	request(http.MethodDelete, editPath, nil, withMatch(`"4"`), http.StatusUnauthorized)
	request(http.MethodDelete, editPath, sessionB, http.Header{"Authorization": {"Bearer token"}, "Origin": {canonical}, "X-Csrf-Token": {csrfB}, "If-Match": {`"4"`}}, http.StatusUnauthorized)
	request(http.MethodDelete, editPath, sessionB, http.Header{"Origin": {"https://evil.example"}, "X-Csrf-Token": {csrfB}, "If-Match": {`"4"`}}, http.StatusForbidden)
	request(http.MethodDelete, "/api/v1/transactions/not-a-uuid", sessionB, withMatch(`"4"`), http.StatusBadRequest)
	request(http.MethodDelete, editPath, sessionB, http.Header{"Origin": {canonical}, "X-Csrf-Token": {csrfB}, "If-Match": {`"4"`, `"5"`}}, http.StatusBadRequest)
	require(strings.Contains(request(http.MethodDelete, editPath, sessionB, jsonHeaders, http.StatusPreconditionRequired).Body.String(), `"code":"precondition_required"`), "delete 428")
	request(http.MethodDelete, "/api/v1/transactions/99999999-9999-4999-8999-999999999999", sessionB, withMatch(`"4"`), http.StatusNotFound)
	for _, stale := range []string{"*", `W/"4"`} {
		request(http.MethodDelete, editPath, sessionB, withMatch(stale), http.StatusPreconditionFailed)
	}
	require(strings.Contains(request(http.MethodDelete, editPath, sessionB, withMatch(`"4"`), http.StatusConflict).Body.String(), `"code":"transaction_not_trashed"`), "active delete 409")
	request(http.MethodPost, trashURL, sessionB, withMatch(`"4"`), http.StatusNoContent)
	request(http.MethodDelete, editPath, sessionB, withMatch(`"4"`), http.StatusPreconditionFailed)
	delRec := request(http.MethodDelete, editPath, sessionB, withMatch(`"5"`), http.StatusNoContent)
	require(delRec.Header().Get("ETag") == "" && delRec.Body.Len() == 0, "delete response = %v / %q", delRec.Header(), delRec.Body.String())
	request(http.MethodDelete, editPath, sessionB, withMatch(`"5"`), http.StatusNotFound)
	var replayAfterDel generated.CreatedTransaction
	must(json.NewDecoder(requestBody(http.MethodPost, "/api/v1/transactions", sessionB, idTxHeaders, idBody, http.StatusOK).Body).Decode(&replayAfterDel))
	require(replayAfterDel.Id == idTx.Id && scalar("SELECT count(*) FROM transactions") == 1, "replay after permanent delete = %+v", replayAfterDel)
	requestBody(http.MethodPost, "/api/v1/transactions", sessionB, idTxHeaders, strings.Replace(idBody, "500", "550", 1), http.StatusConflict)

	request(http.MethodDelete, "/api/v1/transactions/trash", nil, jsonHeaders, http.StatusUnauthorized)
	request(http.MethodDelete, "/api/v1/transactions/trash", sessionB, http.Header{"Authorization": {"Bearer token"}, "Origin": {canonical}, "X-Csrf-Token": {csrfB}}, http.StatusUnauthorized)
	request(http.MethodDelete, "/api/v1/transactions/trash", sessionB, http.Header{"Origin": {"https://evil.example"}, "X-Csrf-Token": {csrfB}}, http.StatusForbidden)
	request(http.MethodDelete, "/api/v1/transactions/trash", sessionB, jsonHeaders, http.StatusNoContent)
	request(http.MethodPost, "/api/v1/transactions/"+createdTx["id"].(string)+"/trash", sessionB, withMatch(`"1"`), http.StatusNoContent)
	requestBody(http.MethodDelete, cpURL+renCP.Id, sessionB, withMatch(renCP.Etag), "", http.StatusConflict)
	emptyRec := request(http.MethodDelete, "/api/v1/transactions/trash", sessionB, jsonHeaders, http.StatusNoContent)
	require(emptyRec.Body.Len() == 0 && scalar("SELECT count(*) FROM transactions") == 0, "empty trash = %q", emptyRec.Body.String())
	var replayAfterEmpty generated.CreatedTransaction
	must(json.NewDecoder(requestBody(http.MethodPost, "/api/v1/transactions", sessionB, txHeaders, txBody, http.StatusOK).Body).Decode(&replayAfterEmpty))
	require(replayAfterEmpty.Id == createdTx["id"].(string) && scalar("SELECT count(*) FROM transactions") == 0, "replay after empty trash = %+v", replayAfterEmpty)
	requestBody(http.MethodDelete, cpURL+renCP.Id, sessionB, withMatch(renCP.Etag), "", http.StatusNoContent)

	categoryIDs := map[string]string{}
	for _, group := range []string{"expense", "income", "investment"} {
		var cat generated.ActiveCategory
		rec := requestBody(http.MethodPost, "/api/v1/categories", sessionB, jsonHeaders, `{"name":"Sample","group":"`+group+`"}`, http.StatusCreated)
		must(json.NewDecoder(rec.Body).Decode(&cat))
		categoryIDs[group] = cat.Id
	}
	for i, tc := range []struct{ kind, group, date string }{
		{"refund", "expense", "1900-01-01"},
		{"income", "income", "2100-12-31"},
		{"investment_contribution", "investment", "2026-01-01"},
		{"investment_withdrawal", "investment", "2026-01-02"},
	} {
		hdr := http.Header{"Authorization": {"Bearer " + tokB.Secret}, "Content-Type": {"application/json"}, "Idempotency-Key": {fmt.Sprintf("aaaaaaab-1111-4111-8111-%012d", i)}}
		body := fmt.Sprintf(`{"type":%q,"amount_cents":1,"currency":"EUR","transaction_date":%q,"category_id":%q,"counterparty_name":"%s"}`, tc.kind, tc.date, categoryIDs[tc.group], strings.Repeat(escaped, 200))
		requestBody(http.MethodPost, "/api/v1/transactions", nil, hdr, body, http.StatusCreated)
	}

	providerDown.Store(false)
	now = base.Add(15*time.Minute + 7*24*time.Hour)
	request(http.MethodGet, "/api/v1/session", sessionB, nil, http.StatusUnauthorized)
	callback, binding = login("/reports", "")
	sessionR := finish(callback, binding, "/reports")
	callback, binding = login("/references", "")
	sessionC := finish(callback, binding, "/references")
	createdC := now
	for day := 6; day < 30; day += 6 {
		now = createdC.Add(time.Duration(day) * 24 * time.Hour)
		request(http.MethodGet, "/api/v1/session", sessionC, activity, http.StatusOK)
	}
	now = createdC.Add(30 * 24 * time.Hour)
	request(http.MethodGet, "/api/v1/session", sessionC, nil, http.StatusUnauthorized)
	must(a.CleanupExpired(t.Context()))
	require(scalar("SELECT count(*) FROM login_attempts") == 0 && scalar("SELECT count(*) FROM browser_sessions") == 0, "expired rows survived cleanup")
	request(http.MethodGet, "/api/v1/categories", nil, http.Header{"Authorization": {"Bearer " + tokB.Secret}}, http.StatusOK)
	callback, binding = login("/tokens", "")
	oldSession := finish(callback, binding, "/tokens")
	callback, binding = login("/entry", "")
	backup, dst := t.TempDir()+"/snapshot", t.TempDir()+"/restored.db"
	must(database.Backup(t.Context(), dbPath, backup, true))
	headers := http.Header{"Origin": {canonical}, "X-Csrf-Token": {csrf(oldSession)}}
	request(http.MethodPost, "/api/v1/tokens/"+tokB.Id+"/revoke", oldSession, headers, http.StatusNoContent)
	request(http.MethodPost, "/api/v1/logout", oldSession, headers, http.StatusNoContent)
	must(db.Close())
	must(database.Restore(t.Context(), dbPath, backup, dst))
	db, err = database.Open(t.Context(), dst)
	must(err)
	handler = newHandler()
	probes := &httpapi.Probes{Metrics: metrics}
	probes.Reader.Store(db.Reader())
	ready := httptest.NewRecorder()
	probes.Handler().ServeHTTP(ready, httptest.NewRequest(http.MethodGet, "/health/ready", nil))
	require(ready.Code == http.StatusOK, "recovered readiness = %d", ready.Code)
	request(http.MethodGet, "/api/v1/session", oldSession, nil, http.StatusUnauthorized)
	request(http.MethodGet, "/api/v1/categories", nil, http.Header{"Authorization": {"Bearer " + tokB.Secret}}, http.StatusUnauthorized)
	finish(callback, binding, failure)
	callback, binding = login("/tokens", "")
	fresh := finish(callback, binding, "/tokens")
	headers.Set("X-Csrf-Token", csrf(fresh))
	headers.Set("Content-Type", "application/json")
	var replacement generated.CreatedAutomationToken
	must(json.NewDecoder(requestBody(http.MethodPost, "/api/v1/tokens", fresh, headers, `{"name":"Replacement"}`, http.StatusCreated).Body).Decode(&replacement))
	retry := http.Header{"Authorization": {"Bearer " + replacement.Secret}, "Content-Type": {"application/json"}, "Idempotency-Key": {txKey}}
	var recovered generated.CreatedTransaction
	must(json.NewDecoder(requestBody(http.MethodPost, "/api/v1/transactions", nil, retry, txBody, http.StatusOK).Body).Decode(&recovered))
	require(recovered.Id == replayAfterEmpty.Id, "restored submission changed identity")
	request(http.MethodGet, "/api/v1/transactions/"+recovered.Id, fresh, nil, http.StatusNotFound)
	metricsRec := httptest.NewRecorder()
	metrics.Handler().ServeHTTP(metricsRec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := metricsRec.Body.String()
	require(strings.Contains(body, `operation="get_session"`), "sqlite operation metrics missing")
	require(strings.Contains(body, `operation="list_entry_suggestions"`), "entry suggestions metrics missing")
	require(strings.Contains(body, `operation="list_transactions"`), "list transactions metrics missing")
	require(strings.Contains(body, `operation="get_transaction"`) && strings.Contains(body, `operation="update_transaction"`), "edit transaction metrics missing")
	require(strings.Contains(body, `operation="list_references"`) && strings.Contains(body, `operation="update_category"`) && strings.Contains(body, `operation="delete_counterparty"`), "reference metrics missing")
	require(strings.Contains(body, `operation="list_trashed_transactions"`) && strings.Contains(body, `operation="trash_transaction"`) && strings.Contains(body, `operation="restore_transaction"`) && strings.Contains(body, `operation="delete_transaction"`) && strings.Contains(body, `operation="empty_trash"`), "trash metrics missing")
	require(strings.Contains(body, `operation="get_dashboard_summary"`), "dashboard metrics missing")
	require(strings.Contains(body, `operation="get_period_report"`), "period report metrics missing")
	require(strings.Contains(body, `operation="create_automation_token"`) && strings.Contains(body, `operation="get_automation_token"`) && strings.Contains(body, `operation="list_automation_tokens"`) && strings.Contains(body, `operation="revoke_automation_token"`), "token metrics missing")
	require(strings.Contains(body, `reason="unauthorized"`), "auth rejection metrics missing")
	require(strings.Contains(body, "moneyrows_auth_sign_in_failures_total") && !strings.Contains(body, "moneyrows_auth_sign_in_failures_total 0"), "sign-in failure counter not incremented")
	logs := logBuf.String()
	require(strings.Contains(logs, `"msg":"automation token created"`) && strings.Contains(logs, `"msg":"automation token revoked"`), "token lifecycle logs missing: %s", logs)
	for _, secret := range []string{oldSession.Value, fresh.Value, replacement.Secret, sessionB.Value, sessionR.Value, sessionC.Value, csrfA, syntheticSubject, tokA.Secret, tokB.Secret, tokAHash, tokA.Id, tokB.Id, "Home Script", "Backup Sync", "Café", "Coffee", "Corner Grocer", "Updated Shop", archivedCat["id"], renCat.Etag, renCP.Etag, txKey, txSentinel, editSentinel, "Corner Market", cpID, createdTx["id"].(string), idTx.Id} {
		require(!strings.Contains(body, secret), "sensitive value leaked into metrics")
		require(!strings.Contains(logs, secret), "sensitive value leaked into logs")
	}
}
