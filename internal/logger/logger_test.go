package logger

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

func TestSyncAndClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.log")
	log, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	log.Info("before sync")
	if err := log.Sync(); err != nil {
		t.Fatal(err)
	}
	log.Info("after sync")
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	log.Info("late message")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("closed log reopened")
	}
}

type failingSink struct {
	closed            int
	syncErr, closeErr error
}

func (s *failingSink) Write(b []byte) (int, error) { return len(b), nil }
func (s *failingSink) Sync() error                 { return s.syncErr }
func (s *failingSink) Close() error                { s.closed++; return s.closeErr }

func TestCloseReportsBothErrors(t *testing.T) {
	sink := &failingSink{syncErr: errors.New("flush"), closeErr: errors.New("close")}
	log := &FileLogger{Logger: zap.New(zapcore.NewCore(zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig()), sink, zapcore.InfoLevel)), writer: sink}
	for range 2 {
		err := log.Close()
		if !errors.Is(err, sink.syncErr) || !errors.Is(err, sink.closeErr) {
			t.Fatalf("close: %v", err)
		}
	}
	if sink.closed != 1 {
		t.Fatalf("close calls: %d", sink.closed)
	}
}
