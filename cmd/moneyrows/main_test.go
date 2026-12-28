package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nreymundo/moneyrows/internal/database"
	"github.com/nreymundo/moneyrows/internal/httpapi"
)

// testDBPath returns a fresh database path inside t.TempDir().
func testDBPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "moneyrows.db")
}

func TestRunInitCreatesDatabase(t *testing.T) {
	path := testDBPath(t)
	t.Setenv("MONEYROWS_DATABASE_PATH", path)

	if err := runInit(); err != nil {
		t.Fatalf("runInit: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("database file not created: %v", err)
	}
}

func TestRunInitRefusesOverwrite(t *testing.T) {
	path := testDBPath(t)
	t.Setenv("MONEYROWS_DATABASE_PATH", path)

	if err := runInit(); err != nil {
		t.Fatalf("first runInit: %v", err)
	}
	err := runInit()
	if !errors.Is(err, database.ErrExists) {
		t.Fatalf("second runInit: expected ErrExists, got %v", err)
	}
}

func TestRunServeFailsOnMissingDatabase(t *testing.T) {
	path := testDBPath(t)
	t.Setenv("MONEYROWS_DATABASE_PATH", path)
	t.Setenv("MONEYROWS_ADDR", "127.0.0.1:0")
	t.Setenv("MONEYROWS_PROBES_ADDR", "127.0.0.1:0")

	err := runServe()
	if !errors.Is(err, database.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	// The database file must not have been created.
	if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("runServe created a database file; normal startup must never create storage")
	}
}

func TestRunServeFailsOnNonWritableDatabase(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses file permission bits")
	}
	path := testDBPath(t)
	t.Setenv("MONEYROWS_DATABASE_PATH", path)
	t.Setenv("MONEYROWS_ADDR", "127.0.0.1:0")
	t.Setenv("MONEYROWS_PROBES_ADDR", "127.0.0.1:0")

	if err := runInit(); err != nil {
		t.Fatalf("runInit: %v", err)
	}
	// A writable directory with a read-only database file must not serve:
	// SQLite mode=rw would otherwise fall back to read-only silently.
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	defer func() { _ = os.Chmod(path, 0o600) }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runServeContext(ctx, &probeState{}) }()
	select {
	case err := <-done:
		if !errors.Is(err, database.ErrInvalidStorage) {
			t.Fatalf("expected ErrInvalidStorage, got %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("runServeContext kept serving on a non-writable database")
	}
}

func TestProbesHandler(t *testing.T) {
	path := testDBPath(t)
	ctx := context.Background()

	db, err := database.Init(ctx, path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer db.Close()

	probes := &probeState{}
	probes.setDB(db)

	server := &http.Server{Handler: probes.handler()}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = server.Serve(listener) }()
	defer func() { _ = server.Shutdown(context.Background()) }()

	base := "http://" + listener.Addr().String()
	client := &http.Client{Timeout: 5 * time.Second}

	// Before startup completes: startup and ready are 503, live is 200.
	assertStatus(t, client, base+"/health/startup", http.StatusServiceUnavailable)
	assertStatus(t, client, base+"/health/live", http.StatusOK)
	assertStatus(t, client, base+"/health/ready", http.StatusServiceUnavailable)

	// After startup: all three are 200.
	probes.setStartup(true)
	assertStatus(t, client, base+"/health/startup", http.StatusOK)
	assertStatus(t, client, base+"/health/live", http.StatusOK)
	assertStatus(t, client, base+"/health/ready", http.StatusOK)

	// During shutdown: ready becomes 503, live stays 200.
	probes.setShutdown(true)
	assertStatus(t, client, base+"/health/startup", http.StatusOK)
	assertStatus(t, client, base+"/health/live", http.StatusOK)
	assertStatus(t, client, base+"/health/ready", http.StatusServiceUnavailable)
}

func TestServeGracefulShutdown(t *testing.T) {
	path := testDBPath(t)
	ctx := context.Background()

	db, err := database.Init(ctx, path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}

	// Reopen through Open to simulate normal startup.
	db.Close()
	db, err = database.Open(ctx, path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	probes := &probeState{}
	probes.setDB(db)
	probes.setStartup(true)

	dist := fstest.MapFS{
		"dist/index.html": {Data: []byte("<!doctype html><title>Moneyrows</title>")},
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	probesListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen probes: %v", err)
	}
	probesServer := &http.Server{Handler: probes.handler()}
	probesErr := make(chan error, 1)
	go func() { probesErr <- probesServer.Serve(probesListener) }()

	serveCtx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- serve(serveCtx, listener, probesServer, probesErr, httpapi.NewHandler(dist), db, probes, shutdownTimeout)
	}()

	client := &http.Client{Timeout: 5 * time.Second}
	response, err := client.Get("http://" + listener.Addr().String() + "/")
	if err != nil {
		cancel()
		t.Fatalf("GET serving listener: %v", err)
	}
	body, readErr := io.ReadAll(response.Body)
	response.Body.Close()
	if readErr != nil {
		cancel()
		t.Fatalf("read response: %v", readErr)
	}
	if response.StatusCode != http.StatusOK || !strings.Contains(string(body), "Moneyrows") {
		cancel()
		t.Fatalf("unexpected response: status=%d body=%q", response.StatusCode, body)
	}

	// Probes should report ready while serving.
	assertStatus(t, client, "http://"+probesListener.Addr().String()+"/health/ready", http.StatusOK)

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("graceful shutdown returned an error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not stop after cancellation")
	}

	// After shutdown, the database lock must be released: a new Open succeeds.
	db2, err := database.Open(ctx, path)
	if err != nil {
		t.Fatalf("Open after shutdown (lock not released): %v", err)
	}
	db2.Close()
}

func TestRunServeAppListenFailureNeverSetsStartup(t *testing.T) {
	ctx := context.Background()
	path := testDBPath(t)
	db, err := database.Init(ctx, path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close Init DB: %v", err)
	}
	appListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("occupy app address: %v", err)
	}
	defer appListener.Close()
	probesListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve probes address: %v", err)
	}
	probesAddr := probesListener.Addr().String()
	probesListener.Close()
	t.Setenv("MONEYROWS_DATABASE_PATH", path)
	t.Setenv("MONEYROWS_ADDR", appListener.Addr().String())
	t.Setenv("MONEYROWS_PROBES_ADDR", probesAddr)

	probes := &probeState{}
	if err := runServeContext(ctx, probes); err == nil {
		t.Fatal("runServeContext succeeded with an occupied app address")
	}
	probes.mu.RLock()
	startup := probes.startup
	probes.mu.RUnlock()
	if startup {
		t.Fatal("startup readiness was set before the app listener was bound")
	}
	reopened, err := database.Open(ctx, path)
	if err != nil {
		t.Fatalf("database lock was not released after listen failure: %v", err)
	}
	reopened.Close()
}

func TestServeDrainTimeoutCancelsInflightRequest(t *testing.T) {
	ctx := context.Background()
	path := testDBPath(t)
	db, err := database.Init(ctx, path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	probes := &probeState{}
	probes.setDB(db)
	probes.setStartup(true)
	appListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen app: %v", err)
	}
	probesListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen probes: %v", err)
	}
	probesServer := &http.Server{Handler: probes.handler()}
	probesErr := make(chan error, 1)
	go func() { probesErr <- probesServer.Serve(probesListener) }()

	started := make(chan struct{})
	canceled := make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(canceled)
	})
	serveCtx, cancelServe := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- serve(serveCtx, appListener, probesServer, probesErr, handler, db, probes, 50*time.Millisecond)
	}()
	clientDone := make(chan struct{})
	go func() {
		client := &http.Client{Timeout: 5 * time.Second}
		response, err := client.Get("http://" + appListener.Addr().String())
		if err == nil {
			response.Body.Close()
		}
		close(clientDone)
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("request did not reach the blocking handler")
	}
	cancelServe()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("drain timeout error = %v, want context deadline", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server did not force close after the drain timeout")
	}
	select {
	case <-canceled:
	default:
		t.Fatal("shutdown returned before the in-flight request context was canceled")
	}
	<-clientDone
	reopened, err := database.Open(ctx, path)
	if err != nil {
		t.Fatalf("database lock was not released after forced shutdown: %v", err)
	}
	reopened.Close()
}

func TestServeListenerFailureClosesOtherServerAndDatabase(t *testing.T) {
	for _, failed := range []string{"app", "probes"} {
		t.Run(failed, func(t *testing.T) {
			ctx := context.Background()
			path := testDBPath(t)
			db, err := database.Init(ctx, path)
			if err != nil {
				t.Fatalf("Init: %v", err)
			}
			probes := &probeState{}
			probes.setDB(db)
			probes.setStartup(true)
			appListener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("listen app: %v", err)
			}
			probesListener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("listen probes: %v", err)
			}
			probesServer := &http.Server{Handler: probes.handler()}
			probesErr := make(chan error, 1)
			go func() { probesErr <- probesServer.Serve(probesListener) }()
			done := make(chan error, 1)
			go func() {
				done <- serve(context.Background(), appListener, probesServer, probesErr,
					http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }),
					db, probes, time.Second)
			}()
			client := &http.Client{Timeout: time.Second}
			response, err := client.Get("http://" + appListener.Addr().String())
			if err != nil {
				t.Fatalf("GET before listener failure: %v", err)
			}
			response.Body.Close()

			if failed == "app" {
				appListener.Close()
			} else {
				probesListener.Close()
			}
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("unexpected listener failure returned nil")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("listener failure did not stop the server set")
			}
			reopened, err := database.Open(ctx, path)
			if err != nil {
				t.Fatalf("database lock was not released: %v", err)
			}
			reopened.Close()
			if failed == "probes" {
				if response, err := client.Get("http://" + appListener.Addr().String()); err == nil {
					response.Body.Close()
					t.Fatal("app listener remained open after probes failure")
				}
			}
		})
	}
}

func TestLogFailureSanitizesErrors(t *testing.T) {
	var output bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&output, nil))
	const secret = "/private/moneyrows.db SELECT private_sql"
	err := fmt.Errorf("open %s: %w", secret, database.ErrNotFound)

	logFailure(logger, err)
	got := output.String()
	if strings.Contains(got, secret) || strings.Contains(got, "private_sql") {
		t.Fatalf("log contains raw error details: %s", got)
	}
	if !strings.Contains(got, `"code":"database_missing"`) {
		t.Fatalf("log lacks a stable error code: %s", got)
	}
	if !strings.Contains(got, `"message":"run moneyrows init with operator-provisioned writable storage before serving"`) {
		t.Fatalf("log lacks an actionable fixed message: %s", got)
	}
}

func assertStatus(t *testing.T, client *http.Client, url string, want int) {
	t.Helper()
	resp, err := client.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	resp.Body.Close()
	if resp.StatusCode != want {
		t.Fatalf("GET %s: status=%d, want %d", url, resp.StatusCode, want)
	}
}
