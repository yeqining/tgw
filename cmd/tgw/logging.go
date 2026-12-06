package main

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
)

// logFile 同时把日志写到终端与数据目录下的 tgw.log。
type logFile struct {
	file   *os.File
	logger *slog.Logger
}

func newLogger(dataDir string) *logFile {
	opts := &slog.HandlerOptions{Level: slog.LevelInfo}
	f, err := os.OpenFile(filepath.Join(dataDir, "tgw.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return &logFile{logger: slog.New(slog.NewJSONHandler(os.Stderr, opts))}
	}
	return &logFile{file: f, logger: slog.New(slog.NewJSONHandler(io.MultiWriter(os.Stderr, f), opts))}
}

func (l *logFile) Close() {
	if l.file != nil {
		l.file.Close()
	}
}
