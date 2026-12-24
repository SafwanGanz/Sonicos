// Package observability provides structured logging and lightweight metrics.
package observability

import (
	"io"
	"log/slog"
	"os"
	"strings"
)

// NewLogger builds a compact, human-readable logger at the given level.
func NewLogger(level string) *slog.Logger {
	return newLogger(os.Stdout, level)
}

func newLogger(output io.Writer, level string) *slog.Logger {
	return slog.New(slog.NewTextHandler(output, &slog.HandlerOptions{
		Level:       ParseLevel(level),
		ReplaceAttr: replaceConsoleAttr,
	}))
}

func replaceConsoleAttr(_ []string, attr slog.Attr) slog.Attr {
	switch attr.Key {
	case slog.TimeKey:
		return slog.String(slog.TimeKey, attr.Value.Time().Format("2006-01-02 15:04:05"))
	case slog.LevelKey:
		level, ok := attr.Value.Any().(slog.Level)
		if !ok {
			return attr
		}
		switch {
		case level < slog.LevelInfo:
			return slog.String(slog.LevelKey, "⚪DEBUG")
		case level < slog.LevelWarn:
			return slog.String(slog.LevelKey, "🟢INFO")
		case level < slog.LevelError:
			return slog.String(slog.LevelKey, "🟡WARN")
		default:
			return slog.String(slog.LevelKey, "🔴ERROR")
		}
	default:
		return attr
	}
}

// ParseLevel maps a string to a slog.Level.
func ParseLevel(value string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
