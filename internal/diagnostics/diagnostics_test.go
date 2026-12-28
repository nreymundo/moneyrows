package diagnostics_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nreymundo/moneyrows/internal/diagnostics"
)

var allowlistedKeys = map[string]bool{
	"time": true, "level": true, "msg": true, "version": true, "request_id": true,
	"method": true, "route": true, "status": true, "duration_ms": true, "code": true, "message": true,
}

func checkAllowlistedJSON(t *testing.T, output string) {
	t.Helper()
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("invalid JSON log line: %v: %s", err, line)
		}
		for key := range record {
			if !allowlistedKeys[key] {
				t.Errorf("non-allowlisted key %q in log line: %s", key, line)
			}
		}
		if ts, ok := record["time"].(string); !ok || !strings.HasSuffix(ts, "Z") {
			t.Errorf("non-UTC timestamp in log line: %s", line)
		}
	}
}

func scrapeMetrics(metrics *diagnostics.Metrics) string {
	rec := httptest.NewRecorder()
	metrics.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	return rec.Body.String()
}

func TestLoggerAllowlistAtEveryLevel(t *testing.T) {
	var output bytes.Buffer
	logger := diagnostics.NewLogger(&output, slog.LevelDebug, "test-version")
	for _, level := range []slog.Level{slog.LevelDebug, slog.LevelInfo, slog.LevelWarn, slog.LevelError} {
		logger.Log(t.Context(), level, "event",
			"request_id", "req-1", "method", "GET", "route", "/api/v1/session",
			"status", 200, "duration_ms", 5, "code", "safe_code", "message", "safe message",
			"sql", "SELECT sentinel-secret", "cookie", "sentinel-secret", "authorization", "sentinel-secret",
			slog.Group("sentinel-secret", slog.String("code", "safe")))
		if !strings.Contains(output.String(), `"level":"`+level.String()+`"`) {
			t.Errorf("event at %s not emitted at that level: %s", level, output.String())
		}
	}
	logger.With("token", "sentinel-secret").Info("with-attr")
	logger.With(slog.Group("sentinel-secret", slog.String("code", "safe"))).Info("with-group")
	if strings.Contains(output.String(), "sentinel-secret") {
		t.Fatalf("sentinel leaked into logs: %s", output.String())
	}
	checkAllowlistedJSON(t, output.String())
	if !strings.Contains(output.String(), `"version":"test-version"`) {
		t.Errorf("version missing from logs: %s", output.String())
	}
	var infoOutput bytes.Buffer
	infoLogger := diagnostics.NewLogger(&infoOutput, slog.LevelInfo, "test-version")
	infoLogger.Debug("hidden", "code", "x")
	if infoOutput.Len() != 0 {
		t.Errorf("debug record not filtered at info level: %s", infoOutput.String())
	}
}

func TestSanitizingWriterBlocksStandardLog(t *testing.T) {
	var output bytes.Buffer
	logger := diagnostics.NewLogger(&output, slog.LevelDebug, "test-version")
	previous := log.Writer()
	log.SetOutput(diagnostics.SanitizingWriter(logger))
	t.Cleanup(func() { log.SetOutput(previous) })

	log.Print("http: TLS handshake error from 192.0.2.1:1234: sentinel-secret")

	got := output.String()
	if strings.Contains(got, "sentinel-secret") || strings.Contains(got, "192.0.2.1") {
		t.Fatalf("unsanitized standard library log: %s", got)
	}
	if strings.Count(got, `"msg":"http server error"`) != 1 {
		t.Fatalf("fixed event missing: %s", got)
	}
	checkAllowlistedJSON(t, got)
}

func TestInstrumentBoundsLabelsAndRedactsSentinels(t *testing.T) {
	metrics := diagnostics.NewMetrics()
	var logOutput bytes.Buffer
	logger := diagnostics.NewLogger(&logOutput, slog.LevelDebug, "test-version")
	sentinel := "sentinel-secret-value"
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/session", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, sentinel)
	})
	mux.HandleFunc("GET /boom", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	handler := metrics.Instrument(logger, mux)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("SENTINEL-METHOD", "/private/"+sentinel, nil)
	req.Header.Set("Cookie", "session="+sentinel)
	handler.ServeHTTP(rec, req)
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/session", nil))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodHead, "/api/v1/session", nil))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/boom", nil))

	body := scrapeMetrics(metrics)
	for _, want := range []string{
		`moneyrows_http_requests_total{method="OTHER",route="other",status="404"}`,
		`method="GET",route="/api/v1/session",status="200"`,
		`method="HEAD",route="/api/v1/session",status="200"`,
		`method="GET",route="/boom",status="500"`,
		"moneyrows_http_request_failures_total",
		"moneyrows_http_in_flight_requests",
		"moneyrows_http_request_duration_seconds",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics missing %s", want)
		}
	}
	if strings.Contains(body, sentinel) || strings.Contains(body, "SENTINEL-METHOD") || strings.Contains(body, "/private/") {
		t.Errorf("sentinel or raw path leaked into metrics: %s", body)
	}
	logs := logOutput.String()
	if strings.Contains(logs, sentinel) {
		t.Errorf("sentinel leaked into request logs: %s", logs)
	}
	if !strings.Contains(logs, `"msg":"request failed"`) || !strings.Contains(logs, `"level":"ERROR"`) {
		t.Errorf("5xx request not logged as error: %s", logs)
	}
	checkAllowlistedJSON(t, logs)
}

func TestObserveSQLOperations(t *testing.T) {
	metrics := diagnostics.NewMetrics()
	var logOutput bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(diagnostics.NewLogger(&logOutput, slog.LevelDebug, "test-version"))
	t.Cleanup(func() { slog.SetDefault(previous) })

	metrics.ObserveSQLOperation("get_session", time.Now().Add(-time.Millisecond), nil)
	metrics.ObserveSQLOperation("get_session", time.Now(), sql.ErrNoRows)
	metrics.ObserveSQLOperation("get_session", time.Now(), errors.New("sentinel db error"))
	metrics.ObserveSQLOperation("get_session", time.Now(), context.Canceled)

	body := scrapeMetrics(metrics)
	for _, want := range []string{
		`moneyrows_sqlite_operations_total{operation="get_session",outcome="ok"} 2`,
		`outcome="error"`, `outcome="canceled"`,
		"moneyrows_sqlite_operation_duration_seconds",
		"moneyrows_startup_timestamp_seconds",
		"go_goroutines",
		"go_build_info",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics missing %s", want)
		}
	}
	if strings.Contains(body, "sentinel db error") {
		t.Errorf("error text leaked into metrics: %s", body)
	}
	logs := logOutput.String()
	if !strings.Contains(logs, `"code":"sqlite_error"`) {
		t.Errorf("sqlite failure log missing code: %s", logs)
	}
	if strings.Contains(logs, "sentinel db error") {
		t.Errorf("error text leaked into logs: %s", logs)
	}
	checkAllowlistedJSON(t, logs)
}
