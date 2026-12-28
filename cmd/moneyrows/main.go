package main

import (
	"cmp"
	"context"
	"errors"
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
	"github.com/nreymundo/moneyrows/internal/httpapi"
	"github.com/nreymundo/moneyrows/web"
)

const (
	shutdownTimeout   = 30 * time.Second
	readHeaderTimeout = 5 * time.Second
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	dbPath := cmp.Or(os.Getenv("MONEYROWS_DATABASE_PATH"), "/data/moneyrows.db")
	command := "serve"
	if len(os.Args) > 1 {
		command = os.Args[1]
	}
	var err error
	switch command {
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
		var probesListener net.Listener
		probesListener, err = net.Listen("tcp", cmp.Or(os.Getenv("MONEYROWS_PROBES_ADDR"), ":9090"))
		if err == nil {
			err = run(ctx, dbPath, cmp.Or(os.Getenv("MONEYROWS_ADDR"), ":8080"), probesListener, authConfig, nil)
		}
	default:
		logger.Error("moneyrows failed", "code", "invalid_command", "message", "use the init or serve command")
		os.Exit(2)
	}
	if err != nil {
		logFailure(logger, err)
		os.Exit(1)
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

func run(ctx context.Context, dbPath, addr string, probesListener net.Listener, authConfig auth.Config, ready chan<- struct{}) (err error) {
	defer probesListener.Close()

	probes := &httpapi.Probes{}
	probesServer := &http.Server{Handler: probes.Handler(), ReadHeaderTimeout: readHeaderTimeout}
	defer probesServer.Close()
	errCh := make(chan error, 2)
	go func() { errCh <- probesServer.Serve(probesListener) }()

	db, err := database.Open(ctx, dbPath)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()

	appListener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	defer appListener.Close()

	probes.Reader.Store(db.Reader())
	if ready != nil {
		close(ready)
	}

	authenticator := auth.NewAuthenticator(authConfig, db.Writer(), time.Now)
	cleanup := time.NewTicker(time.Hour)
	defer cleanup.Stop()

	appServer := &http.Server{Handler: httpapi.NewHandler(web.Dist, authenticator), ReadHeaderTimeout: readHeaderTimeout}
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
				slog.Error("periodic cleanup failed")
			}
			continue
		case <-ctx.Done():
		}
		break
	}
	probes.Shutdown.Store(true)
	slog.Info("shutdown")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	failed = errors.Join(failed, appServer.Shutdown(shutdownCtx), probesServer.Shutdown(shutdownCtx), appServer.Close(), probesServer.Close())
	for range 2 - served {
		if err := <-errCh; !errors.Is(err, http.ErrServerClosed) {
			failed = errors.Join(failed, err)
		}
	}
	return failed
}

func logFailure(logger *slog.Logger, err error) {
	code, message := "startup_failed", "check Moneyrows configuration and storage, then retry"
	switch {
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
