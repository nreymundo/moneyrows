package main

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nreymundo/moneyrows/internal/auth"
	"github.com/nreymundo/moneyrows/internal/database"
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
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- run(ctx, path, "127.0.0.1:0", probesListener, auth.Config{}, ready) }()

	get := func(url string) int {
		resp, err := (&http.Client{Timeout: 5 * time.Second}).Get(url)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}
	if code := get("http://" + probesListener.Addr().String() + "/health/live"); code != http.StatusOK {
		t.Fatalf("liveness: %d", code)
	}
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("run returned before ready: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("run did not become ready within 5 seconds")
	}
	if code := get("http://" + probesListener.Addr().String() + "/health/ready"); code != http.StatusOK {
		t.Fatalf("readiness: %d", code)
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
	if db, err := database.Open(context.Background(), path); err != nil {
		t.Fatalf("storage lock not released: %v", err)
	} else {
		db.Close()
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
