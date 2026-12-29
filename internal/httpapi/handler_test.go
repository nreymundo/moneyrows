package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nreymundo/moneyrows/internal/auth"
	"github.com/nreymundo/moneyrows/internal/database"
	"github.com/nreymundo/moneyrows/internal/diagnostics"
	"github.com/nreymundo/moneyrows/internal/httpapi"
)

func testFS() fstest.MapFS {
	return fstest.MapFS{
		"dist/index.html":           {Data: []byte("<!doctype html><html><body>app</body></html>")},
		"dist/assets/app.js":        {Data: []byte("console.log('app')")},
		"dist/assets/app.css":       {Data: []byte("body{}")},
		"dist/favicon.svg":          {Data: []byte("<svg></svg>")},
		"dist/manifest.webmanifest": {Data: []byte("{}")},
	}
}

func testAuthenticator() *auth.Authenticator {
	return auth.NewAuthenticator(auth.Config{}, nil, time.Now, diagnostics.NewMetrics())
}

func TestHandler(t *testing.T) {
	t.Parallel()
	h := httpapi.NewHandler(testFS(), testAuthenticator(), nil)
	check := func(method, path string, wantStatus int, wantBody, wantType string) {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		if rec.Code != wantStatus {
			t.Errorf("%s %s status = %d, want %d", method, path, rec.Code, wantStatus)
		}
		if body := rec.Body.String(); !strings.Contains(body, wantBody) {
			t.Errorf("%s %s body = %q, want it to contain %q", method, path, body, wantBody)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, wantType) {
			t.Errorf("%s %s Content-Type = %q, want it to contain %q", method, path, ct, wantType)
		}
	}

	check(http.MethodGet, "/", http.StatusOK, "app", "text/html")
	check(http.MethodGet, "/assets/app.js", http.StatusOK, "console.log", "text/javascript")
	check(http.MethodGet, "/assets/app.css", http.StatusOK, "body{}", "text/css")
	check(http.MethodGet, "/favicon.svg", http.StatusOK, "<svg>", "image/svg+xml")
	check(http.MethodGet, "/manifest.webmanifest", http.StatusOK, "{}", "application/manifest+json")
	for _, path := range []string{"/entry", "/entry/", "/healthy", "/healthz", "/sign-in-failed", "/signed-out"} {
		check(http.MethodGet, path, http.StatusOK, "app", "text/html")
	}
	for _, path := range []string{"/api", "/auth", "/api/", "/api/v1/transactions", "/auth/", "/auth/logout"} {
		check(http.MethodGet, path, http.StatusNotFound, "", "")
	}
	check(http.MethodGet, "/api/v1/session", http.StatusUnauthorized, "unauthorized", "application/problem+json")
	check(http.MethodGet, "/api/v1/categories", http.StatusUnauthorized, "unauthorized", "application/problem+json")
	check(http.MethodPost, "/api/v1/categories", http.StatusUnauthorized, "unauthorized", "application/problem+json")
	for _, path := range []string{"/health", "/health/ready", "/assets/missing.js", "/assets/"} {
		check(http.MethodGet, path, http.StatusNotFound, "", "")
	}
	check(http.MethodGet, "/assets/../index.html", http.StatusBadRequest, "", "")
	check(http.MethodPost, "/assets/app.js", http.StatusMethodNotAllowed, "", "")

	rec := httptest.NewRecorder()
	httpapi.NewHandler(fstest.MapFS{}, testAuthenticator(), nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("GET / with no index.html status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
}

func TestSecurityHeaders(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	httpapi.NewHandler(testFS(), testAuthenticator(), nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	for _, header := range []string{"X-Content-Type-Options", "Referrer-Policy", "X-Frame-Options"} {
		if rec.Header().Get(header) == "" {
			t.Errorf("missing security header %q", header)
		}
	}
	csp := rec.Header().Get("Content-Security-Policy")
	for _, directive := range []string{"default-src 'self'", "script-src 'self'", "frame-ancestors 'none'", "base-uri 'self'", "form-action 'self'"} {
		if !slices.Contains(strings.Split(csp, "; "), directive) {
			t.Errorf("CSP missing directive %q: %s", directive, csp)
		}
	}
}

func TestProbesStatuses(t *testing.T) {
	t.Parallel()
	db, err := database.Init(context.Background(), filepath.Join(t.TempDir(), "moneyrows.db"))
	if err != nil {
		t.Fatal(err)
	}
	probes := &httpapi.Probes{Metrics: diagnostics.NewMetrics()}
	handler := probes.Handler()
	paths := []string{"/health/startup", "/health/live", "/health/ready"}
	check := func(want ...int) {
		for i, path := range paths {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			if rec.Code != want[i] {
				t.Errorf("GET %s status = %d, want %d", path, rec.Code, want[i])
			}
		}
	}
	check(http.StatusServiceUnavailable, http.StatusOK, http.StatusServiceUnavailable)
	probes.Reader.Store(db.Reader())
	check(http.StatusOK, http.StatusOK, http.StatusOK)
	db.Reader().SetMaxOpenConns(1)
	conn, err := db.Reader().Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); check(http.StatusOK, http.StatusOK, http.StatusServiceUnavailable) }()
	for deadline := time.Now().Add(5 * time.Second); db.Reader().Stats().WaitCount == 0; runtime.Gosched() {
		if time.Now().After(deadline) {
			t.Fatal("readiness check never waited for a connection")
		}
	}
	probes.Shutdown.Store(true)
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	<-done
	check(http.StatusOK, http.StatusOK, http.StatusServiceUnavailable)
	probes.Shutdown.Store(false)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	check(http.StatusOK, http.StatusOK, http.StatusServiceUnavailable)
}
