package main

import (
	"cmp"
	"context"
	"errors"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/nreymundo/moneyrows/internal/auth"
	"github.com/nreymundo/moneyrows/internal/database"
	"github.com/nreymundo/moneyrows/internal/diagnostics"
	"github.com/nreymundo/moneyrows/internal/httpapi"
	"github.com/nreymundo/moneyrows/internal/reports"
	"github.com/nreymundo/moneyrows/internal/transactions"
	"github.com/nreymundo/moneyrows/web"
)

const (
	shutdownTimeout   = 30 * time.Second
	rollbackTimeout   = 5 * time.Second
	readHeaderTimeout = 5 * time.Second
)

var version = "unknown"

func main() {
	level, levelErr := logLevel()
	logger := diagnostics.NewLogger(os.Stdout, level, version)
	slog.SetDefault(logger)
	log.SetOutput(diagnostics.SanitizingWriter(logger))
	if levelErr != nil {
		logger.Error("moneyrows failed", "code", "invalid_config", "message", levelErr.Error())
		os.Exit(1)
	}

	dbPath := cmp.Or(os.Getenv("MONEYROWS_DATABASE_PATH"), "/data/moneyrows.db")
	command := "serve"
	if len(os.Args) > 1 {
		command = os.Args[1]
	}
	var err error
	switch command {
	case "backup", "validate", "restore":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
		switch {
		case command == "backup" && len(os.Args) == 4 && (os.Args[2] == "live" || os.Args[2] == "stopped"):
			err = database.Backup(ctx, dbPath, os.Args[3], os.Args[2] == "live")
		case command == "validate" && len(os.Args) == 3:
			err = database.ValidateSnapshot(ctx, os.Args[2])
		case command == "restore" && len(os.Args) == 4:
			err = database.Restore(ctx, dbPath, os.Args[2], os.Args[3])
		default:
			logger.Error("moneyrows failed", "code", "invalid_command", "message", "use backup live DIR, backup stopped DIR, validate DIR or restore DIR NEW_DATABASE_PATH")
			os.Exit(2)
		}
		cancel()
		stop()
		if err != nil {
			switch command {
			case "restore":
				logger.Error("moneyrows failed", "code", "restore_failed", "message", "keep access fenced; check locks, snapshot, image compatibility and clean destination")
			case "validate":
				logger.Error("moneyrows failed", "code", "snapshot_invalid", "message", "verify the standalone copy and use a compatible image")
			default:
				logger.Error("moneyrows failed", "code", "backup_failed", "message", "check backup mode, locks, storage and image compatibility; retry with a new directory")
			}
			os.Exit(1)
		}
	case "init":
		var db *database.DB
		db, err = database.Init(context.Background(), dbPath)
		if err == nil {
			err = db.Close()
		}
	case "serve":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		authConfig, configErr := loadAuthConfig()
		if configErr != nil {
			logger.Error("moneyrows failed", "code", "startup_failed", "message", configErr.Error())
			os.Exit(1)
		}
		var probesListener, appListener net.Listener
		probesListener, err = net.Listen("tcp", cmp.Or(os.Getenv("MONEYROWS_PROBES_ADDR"), ":9090"))
		if err == nil {
			appListener, err = net.Listen("tcp", cmp.Or(os.Getenv("MONEYROWS_ADDR"), ":8080"))
		}
		if err == nil {
			metrics := diagnostics.NewMetrics()
			metrics.SetVersion(version)
			err = run(ctx, dbPath, appListener, probesListener, authConfig, metrics, nil)
		}
	default:
		logger.Error("moneyrows failed", "code", "invalid_command", "message", "use init, serve, backup, validate or restore")
		os.Exit(2)
	}
	if err != nil {
		logFailure(logger, err)
		os.Exit(1)
	}
}

func logLevel() (slog.Level, error) {
	switch strings.ToUpper(os.Getenv("MONEYROWS_LOG_LEVEL")) {
	case "", "INFO":
		return slog.LevelInfo, nil
	case "DEBUG":
		return slog.LevelDebug, nil
	case "WARN":
		return slog.LevelWarn, nil
	case "ERROR":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, errors.New("MONEYROWS_LOG_LEVEL must be one of DEBUG, INFO, WARN or ERROR")
	}
}

func loadAuthConfig() (auth.Config, error) {
	secret, err := os.ReadFile(os.Getenv("MONEYROWS_OIDC_CLIENT_SECRET_FILE"))
	if err != nil {
		return auth.Config{}, errors.New("MONEYROWS_OIDC_CLIENT_SECRET_FILE must reference a readable file")
	}
	config := auth.Config{PublicURL: os.Getenv("MONEYROWS_PUBLIC_URL"), OIDCIssuer: os.Getenv("MONEYROWS_OIDC_ISSUER"), OIDCClientID: os.Getenv("MONEYROWS_OIDC_CLIENT_ID"), OIDCSecret: strings.TrimSpace(string(secret))}
	return config, config.Validate()
}

func run(ctx context.Context, dbPath string, appListener, probesListener net.Listener, authConfig auth.Config, metrics *diagnostics.Metrics, ready chan<- struct{}) (err error) {
	defer probesListener.Close()
	defer appListener.Close()

	probes := &httpapi.Probes{Metrics: metrics}
	probesServer := &http.Server{
		Handler:           probes.Handler(),
		ReadHeaderTimeout: readHeaderTimeout,
	}
	defer probesServer.Close()
	errCh := make(chan error, 2)
	go func() { errCh <- probesServer.Serve(probesListener) }()

	db, err := database.Open(ctx, dbPath)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	metrics.RegisterPools(db.Writer(), db.Reader())

	probes.Reader.Store(db.Reader())
	if ready != nil {
		close(ready)
	}

	authenticator := auth.NewAuthenticator(authConfig, db.Writer(), time.Now, metrics)
	txService := transactions.NewService(db.Writer(), db.Reader(), time.Now, metrics)
	reportsService := reports.NewService(db.Reader(), metrics)
	cleanup := time.NewTicker(time.Hour)
	defer cleanup.Stop()

	requestCtx, cancelRequests := context.WithCancel(context.Background())
	defer cancelRequests()
	appServer := &http.Server{
		Handler:           metrics.Instrument(slog.Default(), httpapi.NewHandler(web.Dist, authenticator, txService, reportsService)),
		ReadHeaderTimeout: readHeaderTimeout,
		BaseContext:       func(net.Listener) context.Context { return requestCtx },
	}
	go func() { errCh <- appServer.Serve(appListener) }()
	slog.Info("serving")

	var failed error
	served := 0
	for {
		select {
		case serveErr := <-errCh:
			served = 1
			if !errors.Is(serveErr, http.ErrServerClosed) {
				failed = serveErr
			}
		case <-cleanup.C:
			if err := authenticator.CleanupExpired(ctx); err != nil && !errors.Is(err, context.Canceled) {
				slog.Error("periodic cleanup failed", "code", "cleanup_failed")
			}
			continue
		case <-ctx.Done():
		}
		break
	}
	probes.Shutdown.Store(true)
	slog.Info("shutdown")

	graceCtx, graceCancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer graceCancel()
	failed = errors.Join(failed, shutdown(appServer, probesServer, cancelRequests, graceCtx))

	for range 2 - served {
		if err := <-errCh; !errors.Is(err, http.ErrServerClosed) {
			failed = errors.Join(failed, err)
		}
	}
	return failed
}

func shutdown(appServer, probesServer *http.Server, cancelRequests context.CancelFunc, graceCtx context.Context) error {
	err := errors.Join(appServer.Shutdown(graceCtx), probesServer.Shutdown(graceCtx))
	cancelRequests()
	if err == nil {
		return nil
	}
	rollbackCtx, rollbackCancel := context.WithTimeout(context.Background(), rollbackTimeout)
	defer rollbackCancel()
	err = errors.Join(err, appServer.Shutdown(rollbackCtx), probesServer.Shutdown(rollbackCtx))
	return errors.Join(err, appServer.Close(), probesServer.Close())
}

func logFailure(logger *slog.Logger, err error) {
	code, message := "startup_failed", "check Moneyrows configuration and storage, then retry"
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		code, message = "shutdown_incomplete", "requests did not finish during shutdown; verify storage state before restarting"
	case errors.Is(err, database.ErrNotFound):
		code, message = "database_missing", "run moneyrows init with operator-provisioned writable storage before serving"
	case errors.Is(err, database.ErrExists):
		code, message = "database_exists", "use the existing database or choose a new path; init never overwrites storage"
	case errors.Is(err, database.ErrLockContended):
		code, message = "database_locked", "stop the competing Moneyrows process and verify single-replica storage locking"
	case errors.Is(err, database.ErrInvalidPath), errors.Is(err, database.ErrInvalidStorage), errors.Is(err, database.ErrStaleSidecars):
		code, message = "storage_invalid", "provision writable persistent storage and a compatible initialized database; preserve existing files"
	case database.IsBusy(err):
		code, message = "database_busy", "storage is busy; wait for the competing operation to finish, then retry"
	case errors.Is(err, database.ErrInvalidHistory), errors.Is(err, database.ErrNonSequential), errors.Is(err, database.ErrChecksumMismatch),
		errors.Is(err, database.ErrNoMigrations), errors.Is(err, database.ErrSchemaNewer), errors.Is(err, database.ErrMigrationFailed), errors.Is(err, database.ErrIntegrityCheck):
		code, message = "database_invalid", "restore a verified backup or use a compatible Moneyrows image before restarting"
	case errors.Is(err, database.ErrConnectionsOpen):
		code, message = "connections_open", "outstanding database connections prevented a clean shutdown; verify single-replica storage before restarting"
	}
	logger.Error("moneyrows failed", "code", code, "message", message)
}
