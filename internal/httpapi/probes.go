package httpapi

import (
	"context"
	"database/sql"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/nreymundo/moneyrows/internal/diagnostics"
)

type Probes struct {
	Reader   atomic.Pointer[sql.DB]
	Shutdown atomic.Bool
	Metrics  *diagnostics.Metrics
}

func (p *Probes) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health/startup", func(w http.ResponseWriter, r *http.Request) { status(w, p.Reader.Load() != nil) })
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, r *http.Request) { status(w, true) })
	mux.HandleFunc("GET /health/ready", p.ready)
	mux.Handle("GET /metrics", p.Metrics.Handler())
	return mux
}

func (p *Probes) ready(w http.ResponseWriter, r *http.Request) {
	db := p.Reader.Load()
	if db == nil || p.Shutdown.Load() {
		status(w, false)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	var one int
	start := time.Now()
	err := db.QueryRowContext(ctx, "SELECT 1").Scan(&one)
	p.Metrics.ObserveSQLOperation("readiness_probe", start, err)
	status(w, err == nil && !p.Shutdown.Load())
}

func status(w http.ResponseWriter, ok bool) {
	if !ok {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
}
