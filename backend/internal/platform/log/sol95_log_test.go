package log

import (
	"log/slog"
	"os"
	"strings"
	"testing"
)

func TestUnitLoggerThresholdFiltersMessagesAndDiscardIsSilent(t *testing.T) {
	stream, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	previous := os.Stderr
	os.Stderr = stream
	defer func() { os.Stderr = previous }()
	for _, tc := range []struct {
		name      string
		threshold slog.Level
	}{
		{" DEBUG ", slog.LevelDebug}, {"warn", slog.LevelWarn}, {"WARNING", slog.LevelWarn}, {"error", slog.LevelError},
		{"", slog.LevelInfo}, {"unrecognized", slog.LevelInfo},
	} {
		logger := New(tc.name)
		for _, lv := range []slog.Level{slog.LevelDebug, slog.LevelInfo, slog.LevelWarn, slog.LevelError} {
			if got := logger.Enabled(t.Context(), lv); got != (lv >= tc.threshold) {
				t.Errorf("logger level %q allowed %s = %v", tc.name, lv, got)
			}
		}
	}
	warnings := New("warn")
	warnings.Info("suppressed sample")
	warnings.Warn("visible sample", "taskId", "test")
	Discard().Error("discarded sample")
	content, err := os.ReadFile(stream.Name())
	if err != nil || !strings.Contains(string(content), `level=WARN msg="visible sample" taskId=test`) ||
		strings.Contains(string(content), "suppressed sample") || strings.Contains(string(content), "discarded sample") {
		t.Fatalf("logger output = %q, %v", content, err)
	}
}
