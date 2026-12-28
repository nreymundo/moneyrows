package diagnostics

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/nreymundo/moneyrows/internal/database"
)

type Metrics struct {
	registry       *prometheus.Registry
	requests       *prometheus.CounterVec
	duration       *prometheus.HistogramVec
	inFlight       prometheus.Gauge
	failures       *prometheus.CounterVec
	sqlOperations  *prometheus.CounterVec
	sqlDuration    *prometheus.HistogramVec
	signInFailures prometheus.Counter
	authRejected   *prometheus.CounterVec
	startupTime    prometheus.Gauge
	buildInfo      *prometheus.GaugeVec
}

func NewMetrics() *Metrics {
	m := &Metrics{
		registry: prometheus.NewRegistry(),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "moneyrows", Subsystem: "http", Name: "requests_total",
			Help: "Completed HTTP requests by method, route template and status code."},
			[]string{"method", "route", "status"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "moneyrows", Subsystem: "http", Name: "request_duration_seconds",
			Help: "HTTP request latency in seconds by method and route template."},
			[]string{"method", "route"}),
		inFlight: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: "moneyrows", Subsystem: "http", Name: "in_flight_requests",
			Help: "HTTP requests currently being served."}),
		failures: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "moneyrows", Subsystem: "http", Name: "request_failures_total",
			Help: "HTTP requests answered with a 5xx status code."},
			[]string{"method", "route", "status"}),
		sqlOperations: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "moneyrows", Subsystem: "sqlite", Name: "operations_total",
			Help: "SQLite operations by predefined operation and outcome."},
			[]string{"operation", "outcome"}),
		sqlDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "moneyrows", Subsystem: "sqlite", Name: "operation_duration_seconds",
			Help: "SQLite operation latency in seconds by predefined operation."},
			[]string{"operation"}),
		signInFailures: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: "moneyrows", Subsystem: "auth", Name: "sign_in_failures_total",
			Help: "Sign-in attempts that failed safely to manual retry."}),
		authRejected: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "moneyrows", Subsystem: "auth", Name: "rejected_total",
			Help: "Rejected authentication attempts by predefined reason."},
			[]string{"reason"}),
		startupTime: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: "moneyrows", Name: "startup_timestamp_seconds",
			Help: "Unix timestamp of process startup."}),
		buildInfo: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: "moneyrows", Name: "build_info",
			Help: "Moneyrows build version."},
			[]string{"version"}),
	}
	m.registry.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		collectors.NewBuildInfoCollector(),
		m.requests, m.duration, m.inFlight, m.failures,
		m.sqlOperations, m.sqlDuration,
		m.signInFailures, m.authRejected, m.startupTime, m.buildInfo,
	)
	m.startupTime.Set(float64(time.Now().Unix()))
	return m
}

func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

func (m *Metrics) RegisterPools(writer, reader *sql.DB) {
	m.registry.MustRegister(
		collectors.NewDBStatsCollector(writer, "writer"),
		collectors.NewDBStatsCollector(reader, "reader"),
	)
}

func (m *Metrics) Instrument(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		m.inFlight.Inc()
		defer m.inFlight.Dec()
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		_, route, found := strings.Cut(r.Pattern, " ")
		if !found {
			route = r.Pattern
		}
		if route == "" {
			route = "other"
		}
		method := boundMethod(r.Method)
		status := sw.status
		if status == 0 {
			status = http.StatusOK
		}
		elapsed := time.Since(start)
		m.requests.WithLabelValues(method, route, strconv.Itoa(status)).Inc()
		m.duration.WithLabelValues(method, route).Observe(elapsed.Seconds())
		level, event := slog.LevelInfo, "request"
		if status >= 500 {
			m.failures.WithLabelValues(method, route, strconv.Itoa(status)).Inc()
			level, event = slog.LevelError, "request failed"
		}
		logger.Log(r.Context(), level, event,
			"request_id", rand.Text(),
			"method", method,
			"route", route,
			"status", status,
			"duration_ms", elapsed.Milliseconds())
	})
}

func (m *Metrics) ObserveSQLOperation(operation string, start time.Time, err error) {
	outcome := "ok"
	switch {
	case err == nil || errors.Is(err, sql.ErrNoRows):
	case database.IsBusy(err):
		outcome = "busy"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		outcome = "canceled"
	default:
		outcome = "error"
	}
	m.sqlOperations.WithLabelValues(operation, outcome).Inc()
	m.sqlDuration.WithLabelValues(operation).Observe(time.Since(start).Seconds())
	switch outcome {
	case "busy":
		slog.Warn("sqlite operation contended", "code", "sqlite_busy")
	case "error":
		slog.Error("sqlite operation failed", "code", "sqlite_error")
	}
}

func (m *Metrics) SetVersion(v string) {
	m.buildInfo.WithLabelValues(v).Set(1)
}

func (m *Metrics) ObserveSignInFailure() {
	m.signInFailures.Inc()
}

func (m *Metrics) ObserveAuthRejected(reason string) {
	m.authRejected.WithLabelValues(reason).Inc()
	slog.Debug("request rejected", "code", "auth_"+reason)
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(p)
}

func boundMethod(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
		http.MethodPatch, http.MethodDelete, http.MethodOptions:
		return method
	default:
		return "OTHER"
	}
}
