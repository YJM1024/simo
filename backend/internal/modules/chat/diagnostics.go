package chat

// Temporary acceptance diagnostics. Enable only in an isolated run with
// SIMO_CHAT_DIAGNOSTICS=1. Values exclude message text and request bodies.

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"
)

type chatDiagnosticTraceKey struct{}

type chatDiagnosticTrace struct {
	logger  *slog.Logger
	id      string
	started time.Time
	last    time.Time
	mu      sync.Mutex
}

func newChatDiagnosticTrace(logger *slog.Logger) *chatDiagnosticTrace {
	if strings.TrimSpace(os.Getenv("SIMO_CHAT_DIAGNOSTICS")) != "1" || logger == nil {
		return nil
	}
	now := time.Now()
	return &chatDiagnosticTrace{logger: logger, id: newID("chatdiag"), started: now, last: now}
}

func chatDiagnosticTraceFrom(ctx context.Context) *chatDiagnosticTrace {
	if ctx == nil {
		return nil
	}
	trace, _ := ctx.Value(chatDiagnosticTraceKey{}).(*chatDiagnosticTrace)
	return trace
}

func withChatDiagnosticTrace(ctx context.Context, trace *chatDiagnosticTrace) context.Context {
	if ctx == nil || trace == nil {
		return ctx
	}
	return context.WithValue(ctx, chatDiagnosticTraceKey{}, trace)
}

func (trace *chatDiagnosticTrace) mark(stage string, attrs ...any) {
	if trace == nil {
		return
	}
	trace.mu.Lock()
	defer trace.mu.Unlock()
	now := time.Now()
	values := []any{"diagnostic_id", trace.id, "stage", stage,
		"phase_ms", float64(now.Sub(trace.last).Microseconds()) / 1000,
		"total_ms", float64(now.Sub(trace.started).Microseconds()) / 1000}
	values = append(values, attrs...)
	trace.logger.Info("chat_diagnostic_stage", values...)
	trace.last = now
}
