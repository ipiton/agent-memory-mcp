// Package logger provides file-based structured logging for MCP diagnostics.
package logger

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"gopkg.in/natefinch/lumberjack.v2"
)

// FileLogger provides file-based logging for MCP diagnostics.
// Thread-safety is provided by the underlying zap.Logger.
type FileLogger struct {
	Logger    *zap.Logger
	writer    io.Closer
	closeOnce sync.Once
	closeErr  error
}

// Lumberjack reopens a closed file on the next write. A late background
// message must not reopen the file after the server has released it.
type logSink struct {
	mu     sync.Mutex
	writer io.WriteCloser
}

func (s *logSink) Write(data []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.writer == nil {
		return len(data), nil
	}
	return s.writer.Write(data)
}

func (s *logSink) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.writer.Close()
	s.writer = nil
	return err
}

// New creates a new FileLogger that writes JSON-formatted logs to the given path.
// Logs are automatically rotated: max 50 MB per file, 3 backups, 30 days retention.
func New(logPath string) (*FileLogger, error) {
	if err := os.MkdirAll(filepath.Dir(logPath), 0755); err != nil {
		return nil, err
	}

	writer := &logSink{writer: &lumberjack.Logger{
		Filename:   logPath,
		MaxSize:    50, // MB
		MaxBackups: 3,
		MaxAge:     30, // days
		Compress:   true,
	}}

	encoderConfig := zap.NewProductionEncoderConfig()
	encoderConfig.TimeKey = "timestamp"
	encoderConfig.EncodeTime = zapcore.ISO8601TimeEncoder
	encoderConfig.LevelKey = "level"
	encoderConfig.MessageKey = "message"
	encoderConfig.CallerKey = "caller"
	encoderConfig.StacktraceKey = "stacktrace"

	core := zapcore.NewCore(
		zapcore.NewJSONEncoder(encoderConfig),
		zapcore.AddSync(writer),
		zapcore.InfoLevel,
	)

	zapLogger := zap.New(core, zap.AddCaller(), zap.AddStacktrace(zapcore.ErrorLevel))

	return &FileLogger{
		Logger: zapLogger,
		writer: writer,
	}, nil
}

// Info logs a message at info level.
func (fl *FileLogger) Info(msg string, fields ...zap.Field) {
	if fl == nil || fl.Logger == nil {
		return
	}
	fl.Logger.Info(msg, fields...)
}

// Warn logs a message at warn level.
func (fl *FileLogger) Warn(msg string, fields ...zap.Field) {
	if fl == nil || fl.Logger == nil {
		return
	}
	fl.Logger.Warn(msg, fields...)
}

// Error logs a message at error level.
func (fl *FileLogger) Error(msg string, fields ...zap.Field) {
	if fl == nil || fl.Logger == nil {
		return
	}
	fl.Logger.Error(msg, fields...)
}

// Close releases the rotating file even if flushing the logger fails.
func (fl *FileLogger) Close() error {
	if fl == nil {
		return nil
	}
	fl.closeOnce.Do(func() {
		fl.closeErr = fl.Sync()
		if fl.writer != nil {
			fl.closeErr = errors.Join(fl.closeErr, fl.writer.Close())
		}
	})
	return fl.closeErr
}

// Sync flushes buffered entries without closing the writer.
func (fl *FileLogger) Sync() error {
	if fl == nil || fl.Logger == nil {
		return nil
	}
	return fl.Logger.Sync()
}
