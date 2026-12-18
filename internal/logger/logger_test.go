package logger

import (
	"context"
	"log/slog"
	"testing"
)

func TestNewLevels(t *testing.T) {
	t.Parallel()
	tests := []struct {
		level string
		debug bool
		info  bool
	}{
		{level: "debug", debug: true, info: true},
		{level: "info", debug: false, info: true},
		{level: "warn", debug: false, info: false},
		{level: "error", debug: false, info: false},
		{level: "unknown", debug: false, info: true},
	}
	for _, tt := range tests {
		t.Run(tt.level, func(t *testing.T) {
			t.Parallel()
			log := New(tt.level)
			if log == nil {
				t.Fatal("nil logger")
			}
			if got := log.Enabled(context.Background(), slog.LevelDebug); got != tt.debug {
				t.Fatalf("debug=%v want=%v", got, tt.debug)
			}
			if got := log.Enabled(context.Background(), slog.LevelInfo); got != tt.info {
				t.Fatalf("info=%v want=%v", got, tt.info)
			}
		})
	}
}
