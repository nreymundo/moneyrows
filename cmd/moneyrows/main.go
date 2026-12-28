// Command moneyrows runs the Moneyrows application server.
//
// Usage:
//
//	moneyrows init   # explicitly create and migrate a new database
//	moneyrows serve  # open the existing database and serve HTTP (default)
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/nreymundo/moneyrows/internal/database"
	"github.com/nreymundo/moneyrows/internal/httpapi"
	"github.com/nreymundo/moneyrows/web"
)

const (
	defaultAddr       = ":8080"
	defaultProbesAddr = ":9090"
	defaultDBPath     = "/data/moneyrows.db"
	shutdownTimeout   = 30 * time.Second
	forceCloseTimeout = 5 * time.Second
	readHeaderTimeout = 5 * time.Second
	probeTimeout      = 2 * time.Second
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	command := "serve"
	if len(os.Args) > 1 {
		command = os.Args[1]
	}
	var err error
	switch command {
	case "init":
		err = runInit()
	case "serve":
		err = runServe()
	default:
		logFailure(slog.Default(), errInvalidCommand)
		os.Exit(2)
	}
	if err != nil {
		logFailure(slog.Default(), err)
		os.Exit(1)
	}
}

var errInvalidCommand = errors.New("invalid command")

type failurePresentation struct {
	code    string
	message string
}

func logFailure(logger *slog.Logger, err error) {
	presentation := failurePresentation{
		code:    "startup_failed",
		message: "check Moneyrows configuration and storage, then retry",
	}
	switch {
	case errors.Is(err, errInvalidCommand):
		presentation = failurePresentation{"invalid_command", "use the init or serve command"}
	case errors.Is(err, database.ErrNotFound):
		presentation = failurePresentation{"database_missing", "run moneyrows init with operator-provisioned writable storage before serving"}
	case errors.Is(err, database.ErrExists):
		presentation = failurePresentation{"database_exists", "use the existing database or choose a new path; init never overwrites storage"}
	case errors.Is(err, database.ErrLockContended):
		presentation = failurePresentation{"database_locked", "stop the competing Moneyrows process and verify single-replica storage locking"}
	case errors.Is(err, database.ErrInvalidPath), errors.Is(err, database.ErrInvalidStorage), errors.Is(err, database.ErrStaleSidecars):
		presentation = failurePresentation{"storage_invalid", "provision writable persistent storage and a compatible initialized database; preserve existing files"}
	case errors.Is(err, database.ErrInvalidHistory), errors.Is(err, database.ErrNonSequential), errors.Is(err, database.ErrChecksumMismatch):
		presentation = failurePresentation{"history_invalid", "restore a verified backup or correct the migration history before restarting"}
	case errors.Is(err, database.ErrNoMigrations):
		presentation = failurePresentation{"migrations_missing", "use a Moneyrows image that embeds the schema migrations"}
	case errors.Is(err, database.ErrSchemaNewer):
		presentation = failurePresentation{"schema_newer", "use a compatible newer Moneyrows image or restore a verified backup"}
	case errors.Is(err, database.ErrMigrationFailed):
		presentation = failurePresentation{"migration_failed", "restore a verified backup or apply a forward correction before restarting"}
	case errors.Is(err, database.ErrIntegrityCheck):
		presentation = failurePresentation{"integrity_failed", "restore a verified backup and check the operator-provisioned storage before restarting"}
	case errors.Is(err, database.ErrConnectionsOpen):
		presentation = failurePresentation{"connections_open", "outstanding database connections prevented a clean shutdown; verify single-replica storage before restarting"}
	case errors.Is(err, context.DeadlineExceeded):
		presentation = failurePresentation{"operation_timeout", "retry after storage becomes available within the operation deadline"}
	case database.IsBusy(err):
		presentation = failurePresentation{"database_busy", "retry after the competing database operation finishes"}
	}
	logger.Error("moneyrows failed", "code", presentation.code, "message", presentation.message)
}

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func runInit() (err error) {
	db, err := database.Init(context.Background(), envOr("MONEYROWS_DATABASE_PATH", defaultDBPath))
	if err != nil {
		return fmt.Errorf("initialize database: %w", err)
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	slog.Info("database initialized")
	return nil
}

type probeState struct {
	mu       sync.RWMutex
	db       *database.DB
	startup  bool
	shutdown bool
}

func (p *probeState) setDB(db *database.DB) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.db = db
}

func (p *probeState) setStartup(ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.startup = ok
}

func (p *probeState) setShutdown(shutdown bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.shutdown = shutdown
}

func (p *probeState) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health/startup", func(w http.ResponseWriter, r *http.Request) {
		p.mu.RLock()
		startup := p.startup
		p.mu.RUnlock()
		if !startup {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /health/ready", func(w http.ResponseWriter, r *http.Request) {
		p.mu.RLock()
		db := p.db
		startup := p.startup
		shutdown := p.shutdown
		p.mu.RUnlock()
		if !startup || shutdown || db == nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), probeTimeout)
		defer cancel()
		if err := db.Reader().PingContext(ctx); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	return mux
}

func runServe() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runServeContext(ctx, &probeState{})
}

func runServeContext(ctx context.Context, probes *probeState) error {
	probesListener, err := net.Listen("tcp", envOr("MONEYROWS_PROBES_ADDR", defaultProbesAddr))
	if err != nil {
		return fmt.Errorf("listen for probes: %w", err)
	}
	probesServer := &http.Server{Handler: probes.handler(), ReadHeaderTimeout: readHeaderTimeout}
	probesErr := make(chan error, 1)
	go func() { probesErr <- probesServer.Serve(probesListener) }()
	defer func() {
		probes.setShutdown(true)
		probesServer.Close()
	}()

	db, err := database.Open(ctx, envOr("MONEYROWS_DATABASE_PATH", defaultDBPath))
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	listener, err := net.Listen("tcp", envOr("MONEYROWS_ADDR", defaultAddr))
	if err != nil {
		return errors.Join(fmt.Errorf("listen for application traffic: %w", err), db.Close())
	}

	// Startup and readiness become visible only after the app listener is bound.
	probes.setDB(db)
	probes.setStartup(true)
	slog.Info("serving")
	return serve(ctx, listener, probesServer, probesErr, httpapi.NewHandler(web.Dist), db, probes, shutdownTimeout)
}

// serve drains both servers after cancellation or either listener failure.
// The database closes last, after request cancellation and connection closure.
func serve(
	ctx context.Context,
	listener net.Listener,
	probesServer *http.Server,
	probesErr chan error,
	handler http.Handler,
	db *database.DB,
	probes *probeState,
	drainTimeout time.Duration,
) (returnErr error) {
	defer func() { returnErr = errors.Join(returnErr, db.Close()) }()
	requestCtx, cancelRequests := context.WithCancel(context.Background())
	defer cancelRequests()
	var inFlight sync.WaitGroup
	server := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			inFlight.Add(1)
			defer inFlight.Done()
			handler.ServeHTTP(w, r)
		}),
		ReadHeaderTimeout: readHeaderTimeout,
		BaseContext:       func(net.Listener) context.Context { return requestCtx },
	}
	appErr := make(chan error, 1)
	go func() { appErr <- server.Serve(listener) }()

	var failed error
	select {
	case err := <-appErr:
		failed = normalizeServerError(err)
		appErr = nil
	case err := <-probesErr:
		failed = normalizeServerError(err)
		probesErr = nil
	case <-ctx.Done():
	}
	probes.setShutdown(true)

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), drainTimeout)
	appShutdownErr := server.Shutdown(shutdownCtx)
	if appShutdownErr != nil {
		cancelRequests()
		server.Close()
	}
	probesShutdownErr := probesServer.Shutdown(shutdownCtx)
	if probesShutdownErr != nil {
		probesServer.Close()
	}
	cancelShutdown()
	cancelRequests()

	if appShutdownErr != nil || probesShutdownErr != nil {
		waitCtx, cancelWait := context.WithTimeout(context.Background(), forceCloseTimeout)
		waited := make(chan struct{})
		go func() {
			inFlight.Wait()
			close(waited)
		}()
		select {
		case <-waited:
		case <-waitCtx.Done():
			failed = errors.Join(failed, waitCtx.Err())
		}
		cancelWait()
	} else {
		inFlight.Wait()
	}
	if appErr != nil {
		failed = errors.Join(failed, normalizeServerError(<-appErr))
	}
	if probesErr != nil {
		failed = errors.Join(failed, normalizeServerError(<-probesErr))
	}
	return errors.Join(failed, appShutdownErr, probesShutdownErr)
}

func normalizeServerError(err error) error {
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
