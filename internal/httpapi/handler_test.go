package httpapi_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nreymundo/moneyrows/internal/database"
	"github.com/nreymundo/moneyrows/internal/httpapi"
)

// testFS returns a minimal in-memory filesystem simulating the Vite build output.
func testFS() fstest.MapFS {
	return fstest.MapFS{
		"dist/index.html":           {Data: []byte("<!doctype html><html><body>app</body></html>")},
		"dist/assets/app.js":        {Data: []byte("console.log('app')")},
		"dist/assets/app.css":       {Data: []byte("body{}")},
		"dist/favicon.svg":          {Data: []byte("<svg></svg>")},
		"dist/manifest.webmanifest": {Data: []byte("{}")},
	}
}

func TestServeEmbeddedIndexAtRoot(t *testing.T) {
	t.Parallel()
	h := httpapi.NewHandler(testFS())
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want %d", rec.Code, http.StatusOK)
	}
	body, _ := io.ReadAll(rec.Result().Body)
	if !strings.Contains(string(body), "app") {
		t.Errorf("GET / body = %q, want index.html content", body)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Errorf("GET / Content-Type = %q, want text/html", ct)
	}
}

func TestServeEmbeddedAsset(t *testing.T) {
	t.Parallel()
	h := httpapi.NewHandler(testFS())
	req := httptest.NewRequest(http.MethodGet, "/assets/app.js", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /assets/app.js status = %d, want %d", rec.Code, http.StatusOK)
	}
	body, _ := io.ReadAll(rec.Result().Body)
	if !strings.Contains(string(body), "console.log") {
		t.Errorf("GET /assets/app.js body = %q, want JS content", body)
	}
}

func TestSPAFallbackServesIndexForUnknownPath(t *testing.T) {
	t.Parallel()
	h := httpapi.NewHandler(testFS())
	for _, path := range []string{"/entry", "/entry/", "/healthy", "/healthz"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want %d (SPA fallback)", path, rec.Code, http.StatusOK)
		}
		body, _ := io.ReadAll(rec.Result().Body)
		if !strings.Contains(string(body), "app") {
			t.Errorf("GET %s body = %q, want index.html content (SPA fallback)", path, body)
		}
	}
}

func TestReservedAPIPathReturns501(t *testing.T) {
	t.Parallel()
	h := httpapi.NewHandler(testFS())
	for _, path := range []string{"/api/v1/categories", "/api/v1/transactions", "/api/"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotImplemented {
			t.Errorf("GET %s status = %d, want %d (reserved)", path, rec.Code, http.StatusNotImplemented)
		}
	}
}

func TestReservedAuthPathReturns501(t *testing.T) {
	t.Parallel()
	h := httpapi.NewHandler(testFS())
	for _, path := range []string{"/auth/login", "/auth/callback", "/auth/logout", "/auth/"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotImplemented {
			t.Errorf("GET %s status = %d, want %d (reserved)", path, rec.Code, http.StatusNotImplemented)
		}
	}
}

func TestSecurityHeadersPresent(t *testing.T) {
	t.Parallel()
	h := httpapi.NewHandler(testFS())
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	for _, header := range []string{
		"Content-Security-Policy",
		"X-Content-Type-Options",
		"Referrer-Policy",
	} {
		if rec.Header().Get(header) == "" {
			t.Errorf("GET / missing security header %q", header)
		}
	}
}

func TestMissingIndexReturns503(t *testing.T) {
	t.Parallel()
	// Simulate a build where index.html was not produced.
	empty := fstest.MapFS{}
	h := httpapi.NewHandler(empty)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET / with no index.html status = %d, want %d", rec.Code, http.StatusServiceUnavailable)
	}
}

func TestNonGETMethodOnAssetReturns405(t *testing.T) {
	t.Parallel()
	h := httpapi.NewHandler(testFS())
	req := httptest.NewRequest(http.MethodPost, "/assets/app.js", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /assets/app.js status = %d, want %d", rec.Code, http.StatusMethodNotAllowed)
	}
}

func TestExactReservedPathsReturn501(t *testing.T) {
	t.Parallel()
	h := httpapi.NewHandler(testFS())
	for _, path := range []string{"/api", "/auth"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotImplemented {
			t.Errorf("GET %s status = %d, want %d", path, rec.Code, http.StatusNotImplemented)
		}
	}
}

func TestMissingAssetReturns404InsteadOfSPA(t *testing.T) {
	t.Parallel()
	h := httpapi.NewHandler(testFS())
	for _, path := range []string{"/assets/missing.js", "/assets/"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s status = %d, want %d", path, rec.Code, http.StatusNotFound)
		}
	}
}

func TestInvalidPathReturns400(t *testing.T) {
	t.Parallel()
	h := httpapi.NewHandler(testFS())
	req := httptest.NewRequest(http.MethodGet, "/assets/../index.html", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("GET invalid path status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
}

func TestProbesStatuses(t *testing.T) {
	t.Parallel()
	db, err := database.Init(context.Background(), filepath.Join(t.TempDir(), "moneyrows.db"))
	if err != nil {
		t.Fatal(err)
	}
	probes := &httpapi.Probes{}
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
	check(http.StatusServiceUnavailable, http.StatusOK, http.StatusServiceUnavailable) // before startup
	probes.Reader.Store(db.Reader())
	check(http.StatusOK, http.StatusOK, http.StatusOK) // serving
	// Shutdown during the SQLite wait must still yield 503.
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
	check(http.StatusOK, http.StatusOK, http.StatusServiceUnavailable) // draining
	probes.Shutdown.Store(false)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	check(http.StatusOK, http.StatusOK, http.StatusServiceUnavailable) // database closed
}
