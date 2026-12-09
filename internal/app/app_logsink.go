package app

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

var (
	crashOutputMu    sync.Mutex
	crashOutputOwner *App
)

func (a *App) installLogSink() error {
	if a.logSink != nil {
		return nil
	}
	sink, err := logsink.Install(a.sinkConfig())
	if err != nil {

		return err
	}
	a.logSink = sink
	a.installCrashOutput()

	cfg := a.configSnapshot()
	home := identityHomeFromConfig(cfg.SourcePath)

	logsink.SetCaptureDir(filepath.Join(home, LogControlDirName, logsink.CaptureDirName))
	applyLogLevels(cfg, LogControlPathIn(home))
	applyLogTaps(cfg, LogControlPathIn(home))
	return nil
}

func (a *App) installCrashOutput() {
	if a.logSink == nil || a.logSink.Dir() == "" {
		return
	}
	path := filepath.Join(a.logSink.Dir(), logsink.CrashName)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		logsink.Warn("logs.error", "cannot open crash output %s: %v", path, err)
		return
	}
	defer f.Close()

	crashOutputMu.Lock()
	err = debug.SetCrashOutput(f, debug.CrashOptions{})
	if err == nil {
		crashOutputOwner = a
	}
	crashOutputMu.Unlock()
	if err != nil {
		logsink.Warn("logs.error", "cannot arm crash output %s: %v", path, err)
	}
}

func (a *App) releaseCrashOutput() {
	crashOutputMu.Lock()
	defer crashOutputMu.Unlock()
	if crashOutputOwner != a {
		return
	}
	_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
	crashOutputOwner = nil
}

func (a *App) sinkConfig() logsink.Config {
	cfg := a.configSnapshot()
	var serviceStderr string
	if cfg.SourcePath != "" {
		if home := identityHomeFromConfig(cfg.SourcePath); home != "" {
			serviceStderr = filepath.Join(home, "log", logsink.StderrName)
		}
	}
	return logsink.Config{
		Dir:               cfg.Logs.Dir,
		ServiceStderrPath: serviceStderr,
		MaxBackups:        cfg.Logs.MaxBackups,
		CompressDays:      cfg.Logs.CompressDays,
		MaxDays:           cfg.Logs.MaxDays,
		MaxBytes:          cfg.Logs.MaxBytes,

		MaxTotalBytes: cfg.Logs.MaxTotalBytes,
	}
}

func validLogMaxTotalBytes(total, maxBytes int64) error {
	roll := maxBytes
	if roll <= 0 {
		roll = logsink.DefaultMaxBytes
	}
	if total < 0 || (total > 0 && total < 2*roll) {
		return fmt.Errorf("logs.max_total_bytes must be zero (take the default, logs.max_bytes times max_backups+1) or at least twice logs.max_bytes (%d)", 2*roll)
	}
	return nil
}

func validLogMaxBytes(n int64) error {
	if n != 0 && (n < logsink.MinMaxBytes || n > logsink.MaxMaxBytes) {
		return fmt.Errorf("logs.max_bytes must be zero (take the default, %d) or between %d and %d", int64(logsink.DefaultMaxBytes), int64(logsink.MinMaxBytes), int64(logsink.MaxMaxBytes))
	}
	return nil
}

func (a *App) listLogs() ([]dashboard.LogFileState, error) {
	if a.logSink == nil {
		return nil, nil
	}
	files, err := a.logSink.List()
	if err != nil {
		return nil, err
	}
	out := make([]dashboard.LogFileState, len(files))
	for i, f := range files {
		out[i] = dashboard.LogFileState{Name: f.Name, Size: f.Size, ModAt: f.Modified}
	}
	return out, nil
}

func (a *App) tailLogs(name string) (*dashboard.LogTailState, error) {
	if a.logSink == nil {
		return nil, fmt.Errorf("logging is disabled")
	}
	lines, err := a.logSink.Tail(name, 400)
	if err != nil {
		return nil, err
	}
	return &dashboard.LogTailState{Name: name, Lines: lines}, nil
}
