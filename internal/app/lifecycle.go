package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/cognitive"
	"github.com/aiii-dot-id/aii-os/internal/conversation"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

func (a *App) lifetime() context.Context {
	if a.bgCtx != nil {
		return a.bgCtx
	}
	return context.Background()
}

var errStopping = errors.New("the identity is stopping")

func (a *App) runBackground(run func()) bool {
	a.bgMu.Lock()
	defer a.bgMu.Unlock()
	if a.stopping {
		return false
	}
	a.bgWG.Add(1)
	go func() {
		defer a.bgWG.Done()
		defer func() {
			if r := recover(); r != nil {
				logsink.Error("boot.error", "background task panicked: %v\n%s", r, debug.Stack())
				panic(r)
			}
		}()
		run()
	}()
	return true
}

func (a *App) untilStopped(ctx context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	if a.bgCtx == nil {
		return ctx, cancel
	}
	stop := context.AfterFunc(a.bgCtx, cancel)
	return ctx, func() { stop(); cancel() }
}

func (a *App) StartEmbedded() (err error) {

	release, err := a.prepareStart()
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			release()
		}
	}()
	choice, err := a.chooseBoot()
	var page *IdentityChoiceRefusal
	if errors.As(err, &page) {
		return a.startAtChoice(page.Choice)
	}
	if err != nil {
		return err
	}
	if choice == bootFirstboot {
		return a.startFirstboot()
	}
	return a.startLive()
}

func (a *App) claimBeforeStart() (release func(), err error) {
	if a.identityClaim != nil {
		return func() {}, nil
	}
	cfg := a.configSnapshot()
	return a.claimStartup(filepath.Dir(cfg.Identity.LedgerPath), cfg.Identity.DBPath)
}

func (a *App) prepareStart() (release func(), err error) {

	took := a.waitForHandover()

	a.startAttempt = takeStartAttempt()
	release, err = took.claim(a.claimBeforeStart)
	if err != nil {
		return nil, took.refusedAfter(err)
	}

	sayLayout := a.moveOldLayoutAtStart()

	home, herr := filepath.Abs(filepath.Dir(a.cfg.Identity.LedgerPath))
	if herr != nil {
		home = filepath.Dir(a.cfg.Identity.LedgerPath)
	}
	cfgPath, cerr := filepath.Abs(a.cfg.SourcePath)
	if cerr != nil {
		cfgPath = a.cfg.SourcePath
	}

	if err := a.installLogSink(); err != nil {
		sayLayout()
		release()
		return nil, err
	}
	logsink.Info("boot.start", "Identity home: %s (config %s)", home, cfgPath)

	logsink.Info("boot.start", "Boot identity: AII OS v%s (build %s)", VersionString(), BuildIdentity())
	sayLayout()

	return release, nil
}

func (a *App) DashboardURL() string {
	if a.dashboard == nil {
		return ""
	}
	local := a.dashboard.LocalURL()
	if local == "" {
		return ""
	}
	return local + "/"
}

func (a *App) SubscribeForegroundNeed(fn func(needed bool, reason string, need uint64)) {
	a.fg.Subscribe(fn)
}

func (a *App) ReportForegroundOSState(kind, detail string, need uint64) error {
	return a.fg.ReportOSState(kind, detail, need)
}

func (a *App) ForegroundOSState() string {
	return a.fg.OSState()
}

func (a *App) TimeWake() {
	a.wakeMu.Lock()
	tf := a.timeFac
	a.wakeMu.Unlock()
	if tf != nil {
		tf.TimeWake()
	}
}

func (a *App) SetPlatformWake(w cognitive.PlatformWake) {
	a.wakeMu.Lock()
	a.platformWake = w

	tf := a.timeFac
	a.wakeMu.Unlock()
	if tf != nil {
		tf.SetPlatformWake(w)
		tf.TimeWake()
	}
}

func (a *App) installPlatformWake() {
	a.wakeMu.Lock()
	w := a.platformWake
	a.wakeMu.Unlock()
	if w == nil {
		a.timeFac.SetPlatformWake(cognitive.NoopWake{})
		return
	}
	a.timeFac.SetPlatformWake(w)
}

func (a *App) SetForeground(live bool) {
	if a.pulseSource != nil {
		a.pulseSource.setOverride(live)
	}
	if live {
		a.gate.Resume()

		a.pn.Returned()
	} else {
		a.gate.Pause()
	}
}

func (a *App) seedHomeDocs() {
	if a.configSnapshot().SourcePath == "" {

		logsink.Info("seed.decision", "no configuration file names a home: the docs are not seeded")
		return
	}
	a.seedSkillsDoc()
	a.seedMethodDoc()
}

func (a *App) Run() {

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigChan)

	if _, err := a.prepareStart(); err != nil {
		log.Fatalf("Startup failed: %v", err)
	}

	choice, err := a.chooseBoot()
	var page *IdentityChoiceRefusal
	if errors.As(err, &page) {
		err = nil
	}
	if err != nil {
		log.Fatalf("Startup refused: %v", err)
	}

	stopCh := watchStopRequest()

	if page != nil {
		if err := a.startAtChoice(page.Choice); err != nil {
			log.Fatalf("Startup failed: %v", err)
		}
	} else if choice == bootFirstboot {
		if err := a.startFirstboot(); err != nil {
			log.Fatalf("Startup failed: %v", err)
		}
	} else {
		if err := a.startLive(); err != nil {
			log.Fatalf("Startup failed: %v", err)
		}
	}

	waitForRunStop(sigChan, stopCh, a.restartCh)

	leaveAfterShutdown(a.Shutdown(context.Background()), a.restarting.Load(), relaunch, os.Exit)
}

func waitForRunStop(sigChan <-chan os.Signal, stopCh, restartCh <-chan struct{}) os.Signal {
	select {
	case sig := <-sigChan:
		if sig != nil {
			logsink.Info("boot.end", "stop signal received: %s", sig.String())
		}
		return sig
	case <-stopCh:
		return nil
	case <-restartCh:
		return nil
	}
}

func leaveAfterShutdown(teardown error, restart bool, relaunch func(teardownFailed bool), exit func(int)) {
	if teardown != nil {
		logsink.Error("boot.error", "shutdown did not complete cleanly: %v", teardown)
	}
	switch {
	case restart:
		if teardown != nil {
			logsink.Warn("boot.decision", "a restart was asked, so the next start is handed the identity all the same: it verifies the record before it extends it")
		}
		relaunch(teardown != nil)
	case teardown != nil:
		exit(1)
	}
}

func (a *App) Restart() error {
	a.restartWith(nil)
	return nil
}

func (a *App) restartWith(prepare func()) {
	a.restartOnce.Do(func() {
		if prepare != nil {
			prepare()
		}
		a.restarting.Store(true)
		if a.restartCh != nil {
			close(a.restartCh)
		}
	})
}

func (a *App) restartBySelf(why string, prepare func()) {
	a.mode.mu.RLock()
	safe, trigger := a.mode.mode == ModeSafe, a.mode.trigger
	a.mode.mu.RUnlock()
	if safe && !safePostures[trigger].degraded && trigger != safeCouldNotStart && trigger != safeKeyMissing {
		logsink.Error("boot.refusal", "a restart nobody asked for was refused: SAFE holds for a finding that only the operator's restart leaves (%s)", why)
		return
	}
	a.restartWith(prepare)
}

type ShutdownPending struct{ Cause error }

func (e *ShutdownPending) Error() string { return "shutdown still in progress: " + e.Cause.Error() }
func (e *ShutdownPending) Unwrap() error { return e.Cause }

func (a *App) Shutdown(ctx context.Context) error {
	a.stopOnce.Do(func() {
		a.stopDone = make(chan struct{})
		a.bgMu.Lock()
		a.stopping = true

		if a.bgStop != nil {
			a.bgStop(a.stopCause())
		}
		if a.bgCancel != nil {
			a.bgCancel()
		}
		a.bgMu.Unlock()
		go func() {
			a.stopErr = a.stop()
			close(a.stopDone)
		}()
	})

	select {
	case <-a.stopDone:
		return a.stopErr
	default:
	}
	select {
	case <-a.stopDone:
		return a.stopErr
	case <-ctx.Done():
		return &ShutdownPending{Cause: ctx.Err()}
	}
}

const stopDrainDefault = 5 * time.Second

func (a *App) stopDrain() time.Duration {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	if a.cfg != nil && a.cfg.Dashboard.StopDrainSeconds > 0 {
		return time.Duration(a.cfg.Dashboard.StopDrainSeconds) * time.Second
	}
	return stopDrainDefault
}

func (a *App) endLeftJobs(reg *tools.Registry, category string) {
	if reg == nil {
		return
	}
	rep, err := reg.EndLeftJobs(a.stopDrain())
	for _, line := range leftJobsLines(rep, runtime.GOOS) {
		logsink.Info(category, "%s", line)
	}
	if err != nil {
		logsink.Warn(category, "%d group(s) the shell left running could not be sent KILL and are held: %v", rep.Unended, err)
	}
}

func leftJobsLines(rep tools.LeftJobsReport, goos string) []string {
	var lines []string
	if sent := rep.ReadEmpty + rep.ShowMember + rep.NotKnown; sent > 0 {
		lines = append(lines, fmt.Sprintf("sent KILL to the groups the shell had left running: %d read with no live member after, %d still showing a member, %d not known", rep.ReadEmpty, rep.ShowMember, rep.NotKnown))
	}
	if rep.RefusedEmpty > 0 {
		lines = append(lines, fmt.Sprintf("%d group(s) the shell had left refused KILL and were then read with nothing live", rep.RefusedEmpty))
	}
	if len(lines) > 0 {
		switch goos {
		case "darwin":
			lines[len(lines)-1] += "; on macOS a process a job started in a session of its own is not among them and may still be running"
		case "linux":
			lines[len(lines)-1] += "; on Linux a process a job started in a session of its own is not among these groups; one that ran behind the operating system's wall ends when that sandbox does"
		}
	}
	return lines
}

func (a *App) WaitForRestart() bool {
	select {
	case <-a.bgCtx.Done():
		return false
	case <-a.restartCh:
		return a.bgCtx.Err() == nil
	}
}

func (a *App) stopCause() conversation.TurnStop {
	if a.restarting.Load() {
		return conversation.RuntimeRestarting
	}
	return conversation.RuntimeShuttingDown
}

func (a *App) stopRunningTurn() {
	cause := a.stopCause()
	a.turnMu.Lock()
	if a.turnCancel != nil {
		a.turnCancel(cause)
	}
	a.turnMu.Unlock()
}

func (a *App) stop() error {
	logsink.Info("boot.end", "shutting down")

	a.stopSafeBeacon()
	a.stopStartRetry()
	a.speechTrouble.stop()

	a.stopRunningTurn()
	a.bgWG.Wait()

	a.endLeftJobs(a.toolReg, "boot.end")
	shutCtx := context.Background()

	if a.dashboard != nil {
		drain, cancel := context.WithTimeout(shutCtx, a.stopDrain())
		err := a.dashboard.Shutdown(drain)
		cancel()
		var cut *dashboard.DrainCut
		switch {
		case err == nil:
		case errors.As(err, &cut):
			logsink.Warn("boot.end", "the dashboard's work had not all ended after %s (dashboard.stop_drain_seconds); its connections are closed, and identity resources remain open until its callbacks return", a.stopDrain())

			if err := a.dashboard.Settle(shutCtx); err != nil {
				return fmt.Errorf("dashboard shutdown: %w", err)
			}
		default:
			return fmt.Errorf("dashboard shutdown: %w", err)
		}
	}
	a.birthMu.Lock()
	defer a.birthMu.Unlock()
	if err := a.acquireTurn(shutCtx); err != nil {
		return fmt.Errorf("resident turn did not quiesce: %w", err)
	}
	err := a.closeLiveResources()

	a.releaseIdentityClaim()
	a.releaseTurn()

	a.fg.Subscribe(nil)
	a.releaseCrashOutput()
	if a.logSink != nil {
		a.logSink.Close()
		a.logSink = nil
	}
	return err
}

func (a *App) closeLiveResources() error {
	a.databaseView.Store(nil)
	a.wakeMu.Lock()
	timeFac := a.timeFac
	a.timeFac = nil
	a.wakeMu.Unlock()
	if timeFac != nil {
		timeFac.Stop()
	}
	if a.executor != nil {
		a.executor.Stop()
		a.executor = nil
	}
	if a.timerOwner != nil {
		a.timerOwner.Stop()
		a.timerOwner = nil
	}

	a.pluginMu.Lock()
	f := a.facility
	a.pluginMu.Unlock()
	var unstopped []string
	if f != nil {
		f.Close()

		unstopped = f.Unretired()
	}

	a.pluginMu.Lock()
	plugins := a.plugins
	sectionActs := a.sectionActs
	a.plugins = nil
	a.sectionActs = nil
	a.activeMeta = nil
	retiring := a.retiring
	a.retiring = nil
	a.pluginMu.Unlock()

	var errs []error
	if len(unstopped) > 0 {
		errs = append(errs, fmt.Errorf("plugins that would not stop: %s", strings.Join(unstopped, " | ")))
	}

	for _, ap := range retiring {
		ctx, cancel := context.WithTimeout(context.Background(), ap.StopBudget())
		if err := ap.CloseQuiet(ctx); err != nil {
			errs = append(errs, fmt.Errorf("stop pinned predecessor %s: %w", ap.ID, err))
		}
		cancel()
	}
	for _, ap := range plugins {
		ctx, cancel := context.WithTimeout(context.Background(), ap.StopBudget())
		if err := ap.Deactivate(ctx); err != nil {
			errs = append(errs, fmt.Errorf("deactivate plugin %s: %w", ap.ID, err))
		}
		cancel()
	}

	if err := a.joinEngineWork(); err != nil {
		errs = append(errs, err)
	}
	for _, sec := range sectionActs {
		if a.sections != nil {
			a.sections.RemoveOwned(sec)
		}
		if err := sec.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close section %s: %w", sec.Decl.ID, err))
		}
	}
	if a.store != nil {
		if err := a.store.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close projection store: %w", err))
		}
		a.store = nil
	}
	if a.ledger != nil {
		if err := a.ledger.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close ledger: %w", err))
		}
		a.ledger = nil
	}
	a.live.Store(false)
	return errors.Join(errs...)
}
