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
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nreymundo/moneyrows/internal/auth"
	"github.com/nreymundo/moneyrows/internal/database"
	"github.com/nreymundo/moneyrows/internal/diagnostics"
)

func TestRunServesUntilCanceled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "moneyrows.db")
	if db, err := database.Init(context.Background(), path); err != nil {
		t.Fatal(err)
	} else if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	probesListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	appListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var logOutput bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(diagnostics.NewLogger(&logOutput, slog.LevelDebug, "test-version"))
	t.Cleanup(func() { slog.SetDefault(previous) })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, path, appListener, probesListener, auth.Config{}, diagnostics.NewMetrics(), ready)
	}()

	client := &http.Client{Timeout: 5 * time.Second}
	get := func(url string) int {
		resp, err := client.Get(url)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}
	probesBase := "http://" + probesListener.Addr().String()
	appBase := "http://" + appListener.Addr().String()
	if code := get(probesBase + "/health/live"); code != http.StatusOK {
		t.Fatalf("liveness: %d", code)
	}
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("run returned before ready: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("run did not become ready within 5 seconds")
	}
	if code := get(probesBase + "/health/ready"); code != http.StatusOK {
		t.Fatalf("readiness: %d", code)
	}

	sentinel := "sentinel-session-value"
	req, err := http.NewRequest(http.MethodGet, appBase+"/api/v1/session", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Cookie", auth.SessionCookieName+"="+sentinel)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, readErr := io.ReadAll(resp.Body)
	resp.Body.Close()
	if readErr != nil {
		t.Fatalf("session body read: %v", readErr)
	}
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("session: %d", resp.StatusCode)
	}
	if strings.Contains(string(body), sentinel) {
		t.Fatalf("sentinel leaked into 401 body: %s", body)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run returned an error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not stop after cancellation")
	}
	if conn, err := net.DialTimeout("tcp", appListener.Addr().String(), time.Second); err == nil {
		conn.Close()
		t.Fatal("app listener still accepting connections after shutdown")
	}
	logs := logOutput.String()
	for _, field := range []string{`"msg":"request"`, `"route":"/api/v1/session"`, `"status":401`, `"request_id":"`} {
		if !strings.Contains(logs, field) {
			t.Errorf("request log missing %s: %s", field, logs)
		}
	}
	if strings.Contains(logs, sentinel) {
		t.Errorf("sentinel leaked into logs: %s", logs)
	}
	if strings.Contains(logs, `"code":"sqlite_error"`) {
		t.Errorf("routine session miss logged as sqlite_error: %s", logs)
	}
	if db, err := database.Open(context.Background(), path); err != nil {
		t.Fatalf("storage lock not released: %v", err)
	} else {
		db.Close()
	}
}

func TestShutdownRollsBackUnfinishedWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "moneyrows.db")
	db, err := database.Init(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	wait := func(ch <-chan struct{}, what string) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for %s", what)
		}
	}
	requestCtx, cancelRequests := context.WithCancel(context.Background())
	started, canceled := make(chan struct{}), make(chan struct{})
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tx, err := db.Writer().BeginTx(r.Context(), nil)
		if err != nil {
			return
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(r.Context(), "CREATE TABLE rollback_marker(id INTEGER)"); err != nil {
			return
		}
		close(started)
		<-r.Context().Done()
		close(canceled)
	}))
	srv.Config.BaseContext = func(net.Listener) context.Context { return requestCtx }
	shutdownBegun := make(chan struct{}, 1)
	srv.Config.RegisterOnShutdown(func() {
		select {
		case shutdownBegun <- struct{}{}:
		default:
		}
	})
	srv.Start()
	defer srv.Close()
	defer cancelRequests()
	go func() {
		resp, err := http.Get(srv.URL)
		if err == nil {
			resp.Body.Close()
		}
	}()
	wait(started, "write handler start")
	graceCtx, graceCancel := context.WithCancel(context.Background())
	defer graceCancel()
	var shutdownErr error
	done := make(chan struct{})
	go func() { shutdownErr = shutdown(srv.Config, &http.Server{}, cancelRequests, graceCtx); close(done) }()
	wait(shutdownBegun, "shutdown begin")
	select {
	case <-canceled:
		t.Fatal("request canceled before grace expiry")
	default:
	}
	if conn, err := net.DialTimeout("tcp", srv.Listener.Addr().String(), time.Second); err == nil {
		conn.Close()
		t.Fatal("listener still accepting during shutdown")
	}
	graceCancel()
	wait(done, "shutdown finish")
	if !errors.Is(shutdownErr, context.Canceled) || errors.Is(shutdownErr, context.DeadlineExceeded) {
		t.Errorf("shutdown error = %v, want grace cancellation without rollback timeout", shutdownErr)
	}
	wait(canceled, "request cancellation")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := database.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("reopen after rollback: %v", err)
	}
	defer reopened.Close()
	var markers int
	if err := reopened.Writer().QueryRow("SELECT count(*) FROM sqlite_master WHERE name = 'rollback_marker'").Scan(&markers); err != nil || markers != 0 {
		t.Errorf("rollback_marker survived rollback: count=%d err=%v", markers, err)
	}
}

func TestLogLevel(t *testing.T) {
	for value, want := range map[string]slog.Level{"": slog.LevelInfo, "INFO": slog.LevelInfo, "debug": slog.LevelDebug, "WARN": slog.LevelWarn, "error": slog.LevelError} {
		t.Setenv("MONEYROWS_LOG_LEVEL", value)
		level, err := logLevel()
		if err != nil || level != want {
			t.Errorf("logLevel(%q) = %v, %v; want %v", value, level, err, want)
		}
	}
	t.Setenv("MONEYROWS_LOG_LEVEL", "sentinel-invalid-level")
	if _, err := logLevel(); err == nil || strings.Contains(err.Error(), "sentinel-invalid-level") || !strings.Contains(err.Error(), "MONEYROWS_LOG_LEVEL") {
		t.Errorf("invalid level error = %v", err)
	}
}

func TestLogFailureSanitizesErrors(t *testing.T) {
	var output bytes.Buffer
	logFailure(slog.New(slog.NewJSONHandler(&output, nil)),
		fmt.Errorf("open %s: %w", "/private/moneyrows.db SELECT private_sql", database.ErrNotFound))
	got := output.String()
	if strings.Contains(got, "/private/moneyrows.db") || !strings.Contains(got, `"code":"database_missing"`) {
		t.Fatalf("unsanitized or uncoded log output: %s", got)
	}
	t.Setenv("MONEYROWS_OIDC_CLIENT_SECRET_FILE", "/private/oidc-secret")
	_, err := loadAuthConfig()
	if err == nil || strings.Contains(err.Error(), "/private/oidc-secret") || !strings.Contains(err.Error(), "MONEYROWS_OIDC_CLIENT_SECRET_FILE") {
		t.Fatalf("unsanitized config error: %v", err)
	}
}
