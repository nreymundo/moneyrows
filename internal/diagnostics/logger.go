package diagnostics

import (
	"io"
	"log/slog"
	"time"
)

func NewLogger(w io.Writer, level slog.Level, version string) *slog.Logger {
	handler := slog.NewJSONHandler(w, &slog.HandlerOptions{Level: level, ReplaceAttr: allowlistAttr})
	return slog.New(handler).With("version", version)
}

func allowlistAttr(groups []string, a slog.Attr) slog.Attr {
	if len(groups) > 0 {
		return slog.Attr{}
	}
	switch a.Key {
	case slog.TimeKey:
		if t, ok := a.Value.Any().(time.Time); ok {
			a.Value = slog.TimeValue(t.UTC())
		}
		return a
	case slog.LevelKey, slog.MessageKey,
		"version", "request_id", "method", "route", "status", "duration_ms", "code", "message":
		return a
	default:
		return slog.Attr{}
	}
}

type fixedMessageWriter struct {
	logger *slog.Logger
}

func (w fixedMessageWriter) Write(p []byte) (int, error) {
	w.logger.Error("http server error")
	return len(p), nil
}

func SanitizingWriter(logger *slog.Logger) io.Writer {
	return fixedMessageWriter{logger: logger}
}
