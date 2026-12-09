//go:build unix

package app

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

const fifoSeedPayload = "FIFOName\n"

type uiNameCallResult struct {
	got string
	ok  bool
}

type fifoReadbackResult struct {
	data []byte
	err  error
}

type fifoDrainResult struct {
	got string
	err error
}

func runSingleFIFOBounded(t *testing.T, fifoToUnblock string, fn func() any) any {
	t.Helper()
	resCh := make(chan any, 1)
	go func() {
		resCh <- fn()
	}()
	select {
	case res := <-resCh:
		return res
	case <-time.After(500 * time.Millisecond):
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			if wf, err := os.OpenFile(fifoToUnblock, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
				_ = wf.Close()
			}
			select {
			case <-resCh:
				t.Fatalf("uiNameFromFile path blocked >500ms on nonregular FIFO %s", fifoToUnblock)
			case <-time.After(5 * time.Millisecond):
			}
		}
		t.Fatalf("uiNameFromFile path blocked >500ms and worker did not exit within 1s cleanup deadline on FIFO %s", fifoToUnblock)
		return nil
	}
}

func makeFIFOApp(t *testing.T) (*App, string) {
	t.Helper()
	dir := t.TempDir()
	led := filepath.Join(dir, "ledger.jsonl")
	a := New(&Config{Identity: IdentityConfig{LedgerPath: led}})
	a.snapshotUILayoutPath(led)
	uiDir := a.uiOverlayDir()
	if err := os.MkdirAll(uiDir, 0o700); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(uiDir, uiNameFileName)
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	return a, fifo
}

func nonblockingFIFOReadback(fifo string) ([]byte, error) {
	rbFD, err := syscall.Open(fifo, syscall.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open FIFO readback O_RDONLY|O_NONBLOCK: %w", err)
	}
	defer syscall.Close(rbFD)
	buf := make([]byte, 32)
	n, rerr := syscall.Read(rbFD, buf)
	if rerr != nil {
		return nil, rerr
	}
	return buf[:n], nil
}

func checkWriterBackedFIFORefusalWithReadback(
	fifo string,
	reader func() (string, bool),
	readback func(string) ([]byte, error),
	readbackTimeout time.Duration,
) error {
	rw, err := os.OpenFile(fifo, os.O_RDWR|syscall.O_NONBLOCK, 0)
	if err != nil {
		return fmt.Errorf("open FIFO O_RDWR|O_NONBLOCK: %w", err)
	}
	defer rw.Close()
	if _, err := rw.WriteString(fifoSeedPayload); err != nil {
		return fmt.Errorf("write FIFO payload: %w", err)
	}

	resCh := make(chan uiNameCallResult, 1)
	go func() {
		g, o := reader()
		resCh <- uiNameCallResult{got: g, ok: o}
	}()

	var res uiNameCallResult
	select {
	case res = <-resCh:
	case <-time.After(500 * time.Millisecond):

		_ = rw.Close()
		select {
		case late := <-resCh:
			return fmt.Errorf("uiNameFromFile blocked >500ms on writer-backed FIFO (after EOF unblock: got=%q ok=%v)", late.got, late.ok)
		case <-time.After(time.Second):
			return errors.New("uiNameFromFile blocked >500ms on writer-backed FIFO and worker did not exit within 1s cleanup deadline")
		}
	}
	if res.got != "" || res.ok {
		return fmt.Errorf("uiNameFromFile(writer-backed FIFO) = (%q, %v), want (\"\", false)", res.got, res.ok)
	}

	rbCh := make(chan fifoReadbackResult, 1)
	go func() {
		data, rerr := readback(fifo)
		rbCh <- fifoReadbackResult{data: data, err: rerr}
	}()

	var rb fifoReadbackResult
	select {
	case rb = <-rbCh:
	case <-time.After(readbackTimeout):

		_ = rw.Close()
		select {
		case late := <-rbCh:
			if len(late.data) == 0 && errors.Is(late.err, io.EOF) {
				return fmt.Errorf("FIFO readback timed out after %v (after clean EOF unblock: %w)", readbackTimeout, late.err)
			}
			if late.err != nil {
				return fmt.Errorf("FIFO readback timed out after %v (late non-EOF result: bytes=%d err=%w)", readbackTimeout, len(late.data), late.err)
			}
			return fmt.Errorf("FIFO readback timed out after %v (late non-EOF result: bytes=%d err=<nil>)", readbackTimeout, len(late.data))
		case <-time.After(time.Second):
			return fmt.Errorf("FIFO readback timed out after %v (readback worker did not exit within 1s cleanup deadline)", readbackTimeout)
		}
	}

	if rb.err != nil {
		if errors.Is(rb.err, syscall.EAGAIN) || errors.Is(rb.err, syscall.EWOULDBLOCK) {
			return fmt.Errorf("FIFO bytes were consumed before nonregular refusal (empty FIFO: %w)", rb.err)
		}
		return fmt.Errorf("FIFO readback I/O failure: %w", rb.err)
	}
	if string(rb.data) != fifoSeedPayload {
		return fmt.Errorf("FIFO bytes altered during nonregular refusal: got %q, want %q", string(rb.data), fifoSeedPayload)
	}
	return nil
}

func runConsumingDoubleWithReadback(
	fifo string,
	readback func(string) ([]byte, error),
	readbackTimeout time.Duration,
) (drained fifoDrainResult, callbackRan bool, err error) {
	drainCh := make(chan fifoDrainResult, 1)
	err = checkWriterBackedFIFORefusalWithReadback(fifo, func() (string, bool) {
		fd, oerr := syscall.Open(fifo, syscall.O_RDONLY|syscall.O_NONBLOCK, 0)
		if oerr != nil {
			drainCh <- fifoDrainResult{err: oerr}
			return "", false
		}
		defer syscall.Close(fd)
		drain := make([]byte, 32)
		n, rerr := syscall.Read(fd, drain)
		if rerr != nil {
			drainCh <- fifoDrainResult{err: rerr}
			return "", false
		}
		drainCh <- fifoDrainResult{got: string(drain[:n])}
		return "", false
	}, readback, readbackTimeout)
	select {
	case drained = <-drainCh:
		callbackRan = true
	default:
		callbackRan = false
	}
	return drained, callbackRan, err
}

func TestUINameNonRegularPromptRefusalFIFO(t *testing.T) {
	t.Run("writerless_fifo_uiNameFromFile_refused_promptly", func(t *testing.T) {
		a, fifo := makeFIFOApp(t)
		res := runSingleFIFOBounded(t, fifo, func() any {
			g, o := a.uiNameFromFile()
			return uiNameCallResult{got: g, ok: o}
		}).(uiNameCallResult)
		if res.got != "" || res.ok {
			t.Fatalf("uiNameFromFile(writerless FIFO) = (%q, %v), want (\"\", false)", res.got, res.ok)
		}
	})

	t.Run("writerless_fifo_unnamed_displayName_refused_promptly", func(t *testing.T) {
		a, fifo := makeFIFOApp(t)
		a.birth = birthRead{read: true, name: ""}
		type dispRes struct {
			disp   string
			unread bool
		}
		res := runSingleFIFOBounded(t, fifo, func() any {
			d, u := a.displayName()
			return dispRes{disp: d, unread: u}
		}).(dispRes)
		if res.disp != "" || res.unread {
			t.Fatalf("unnamed displayName(writerless FIFO) = (%q, unread=%v), want (\"\", false)", res.disp, res.unread)
		}
	})

	t.Run("writerless_fifo_appendUINameSupersededNotice_refused_promptly", func(t *testing.T) {
		dir := t.TempDir()
		_, ledgerPath, _ := birthFixture(t, dir, "Mira")
		st, err := store.NewForTest(filepath.Join(t.TempDir(), "mirror.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		evts, err := ledger.ReadAll(ledgerPath)
		if err != nil {
			t.Fatalf("read signed ledger: %v", err)
		}
		for _, ev := range evts {
			if _, err := st.DB().Exec(
				`INSERT INTO ledger (seq, prev, ts, type, ring, payload, content) VALUES (?, ?, ?, ?, ?, ?, '')`,
				ev.Seq, ev.Prev, ev.Timestamp, string(ev.Type), ev.Ring, string(ev.Payload),
			); err != nil {
				t.Fatalf("seed ledger mirror seq %d: %v", ev.Seq, err)
			}
		}
		a := New(&Config{Identity: IdentityConfig{LedgerPath: ledgerPath}})
		a.store = st
		a.birth = birthRead{read: true, name: "Mira"}
		a.snapshotUILayoutPath(ledgerPath)
		uiDir := a.uiOverlayDir()
		if err := os.MkdirAll(uiDir, 0o700); err != nil {
			t.Fatal(err)
		}
		fifo := filepath.Join(uiDir, uiNameFileName)
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Fatalf("mkfifo: %v", err)
		}

		parts := runSingleFIFOBounded(t, fifo, func() any {
			var p []string
			a.appendUINameSupersededNotice(&p)
			return p
		}).([]string)
		if len(parts) != 0 {
			t.Fatalf("appendUINameSupersededNotice(writerless FIFO) emitted %d parts, want 0", len(parts))
		}
	})

	t.Run("writer_backed_fifo_refused_while_writer_connected_and_regular_file_accepted", func(t *testing.T) {
		a, fifo := makeFIFOApp(t)
		if err := checkWriterBackedFIFORefusalWithReadback(fifo, a.uiNameFromFile, nonblockingFIFOReadback, 500*time.Millisecond); err != nil {
			t.Fatal(err)
		}

		if err := os.Remove(fifo); err != nil {
			t.Fatal(err)
		}
		writeAppUIName(t, a, "RegularAlias")
		if gotReg, okReg := a.uiNameFromFile(); gotReg != "RegularAlias" || !okReg {
			t.Fatalf("uiNameFromFile(regular file) = (%q, %v), want (\"RegularAlias\", true)", gotReg, okReg)
		}
	})

	t.Run("meta_control_consuming_double_fails_readback_promptly", func(t *testing.T) {

		_, fifo := makeFIFOApp(t)
		drained, callbackRan, err := runConsumingDoubleWithReadback(fifo, nonblockingFIFOReadback, 500*time.Millisecond)
		if !callbackRan {
			t.Fatalf("consuming double callback did not run (setup err=%v)", err)
		}
		if drained.err != nil || drained.got != fifoSeedPayload {
			t.Fatalf("consuming double drained (%q, err=%v), want exact seeded payload %q with nil error", drained.got, drained.err, fifoSeedPayload)
		}
		if err == nil || !strings.Contains(err.Error(), "FIFO bytes were consumed") {
			t.Fatalf("consuming test double got err=%v, want specific consumed-bytes failure", err)
		}
		if !errors.Is(err, syscall.EAGAIN) && !errors.Is(err, syscall.EWOULDBLOCK) {
			t.Fatalf("consuming test double got err=%v, want wrapped EAGAIN/EWOULDBLOCK", err)
		}
	})

	t.Run("meta_control_readback_io_error_not_misclassified_as_consumed", func(t *testing.T) {

		_, fifo := makeFIFOApp(t)
		err := checkWriterBackedFIFORefusalWithReadback(fifo, func() (string, bool) {
			return "", false
		}, func(string) ([]byte, error) {
			return nil, syscall.EIO
		}, 500*time.Millisecond)
		if err == nil || !strings.Contains(err.Error(), "FIFO readback I/O failure") || !errors.Is(err, syscall.EIO) {
			t.Fatalf("injected EIO readback got err=%v, want FIFO readback I/O failure wrapping EIO", err)
		}
		if strings.Contains(err.Error(), "FIFO bytes were consumed") {
			t.Fatalf("injected EIO readback misclassified as consumed bytes: %v", err)
		}
	})

	t.Run("meta_control_blocking_readback_interrupted_by_deadline", func(t *testing.T) {
		if runtime.GOOS != "linux" {
			t.Skip("a control of the helper's timeout path: it stages a blocked readback by Go's poller parking a read of an empty FIFO, which it does on Linux; on " + runtime.GOOS + " that read returns EAGAIN at once, so the blocked readback cannot be staged here")
		}

		_, fifo := makeFIFOApp(t)
		blockingGoReadback := func(p string) ([]byte, error) {
			f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK, 0)
			if err != nil {
				return nil, err
			}
			defer f.Close()
			buf := make([]byte, 32)
			n, rerr := f.Read(buf)
			if rerr != nil {
				return nil, rerr
			}
			return buf[:n], nil
		}
		drained, callbackRan, err := runConsumingDoubleWithReadback(fifo, blockingGoReadback, 50*time.Millisecond)
		if !callbackRan {
			t.Fatalf("blocking-readback callback did not run (setup err=%v)", err)
		}
		if drained.err != nil || drained.got != fifoSeedPayload {
			t.Fatalf("blocking-readback setup drained (%q, err=%v), want exact %q", drained.got, drained.err, fifoSeedPayload)
		}
		if err == nil || !strings.Contains(err.Error(), "FIFO readback timed out") || !strings.Contains(err.Error(), "after clean EOF unblock") || !errors.Is(err, io.EOF) {
			t.Fatalf("reintroduced blocking readback got err=%v, want bounded timeout wrapping io.EOF after clean EOF unblock", err)
		}
		if strings.Contains(err.Error(), "FIFO bytes were consumed") {
			t.Fatalf("reintroduced blocking readback misclassified as consumed bytes: %v", err)
		}
	})

	t.Run("meta_control_delayed_io_error_not_misclassified_as_eof_unblock", func(t *testing.T) {
		if runtime.GOOS != "linux" {
			t.Skip("a control of the helper's timeout path: it stages a blocked readback by Go's poller parking a read of an empty FIFO, which it does on Linux; on " + runtime.GOOS + " that read returns EAGAIN at once, so the blocked readback cannot be staged here")
		}

		_, fifo := makeFIFOApp(t)
		delayedEIOAfterWriterClose := func(p string) ([]byte, error) {
			f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK, 0)
			if err != nil {
				return nil, err
			}
			defer f.Close()
			buf := make([]byte, 32)
			n, rerr := f.Read(buf)
			if n != 0 || !errors.Is(rerr, io.EOF) {
				return buf[:n], fmt.Errorf("expected clean EOF from timeout writer close before injecting EIO, got n=%d err=%v", n, rerr)
			}
			return nil, syscall.EIO
		}
		drained, callbackRan, err := runConsumingDoubleWithReadback(fifo, delayedEIOAfterWriterClose, 50*time.Millisecond)
		if !callbackRan {
			t.Fatalf("delayed-EIO callback did not run (setup err=%v)", err)
		}
		if drained.err != nil || drained.got != fifoSeedPayload {
			t.Fatalf("delayed-EIO setup drained (%q, err=%v), want exact %q", drained.got, drained.err, fifoSeedPayload)
		}
		if err == nil || !strings.Contains(err.Error(), "FIFO readback timed out") || !strings.Contains(err.Error(), "late non-EOF result") || !errors.Is(err, syscall.EIO) {
			t.Fatalf("delayed EIO got err=%v, want timeout reporting late non-EOF result wrapping EIO", err)
		}
		if strings.Contains(err.Error(), "after clean EOF unblock") || errors.Is(err, io.EOF) {
			t.Fatalf("delayed EIO misclassified as clean EOF unblock: %v", err)
		}
		if strings.Contains(err.Error(), "FIFO bytes were consumed") {
			t.Fatalf("delayed EIO misclassified as consumed bytes: %v", err)
		}
	})

	t.Run("meta_control_setup_error_reports_promptly_without_callback_hang", func(t *testing.T) {

		missing := filepath.Join(t.TempDir(), "missing.fifo")
		type setupOutcome struct {
			err         error
			drained     fifoDrainResult
			callbackRan bool
		}
		outCh := make(chan setupOutcome, 1)
		go func() {
			d, ran, e := runConsumingDoubleWithReadback(missing, nonblockingFIFOReadback, 500*time.Millisecond)
			outCh <- setupOutcome{err: e, drained: d, callbackRan: ran}
		}()
		select {
		case out := <-outCh:
			if out.callbackRan {
				t.Fatalf("missing-FIFO setup unexpectedly ran callback (drained=%+v err=%v)", out.drained, out.err)
			}
			if out.err == nil || !strings.Contains(out.err.Error(), "open FIFO O_RDWR|O_NONBLOCK") || !errors.Is(out.err, os.ErrNotExist) {
				t.Fatalf("missing-FIFO setup got err=%v, want open FIFO O_RDWR|O_NONBLOCK wrapping ErrNotExist", out.err)
			}
		case <-time.After(500 * time.Millisecond):
			t.Fatalf("missing-FIFO setup hung >500ms waiting on unstarted callback channel")
		}
	})

	t.Run("symlink_to_writerless_fifo_refused_promptly", func(t *testing.T) {
		dir := t.TempDir()
		led := filepath.Join(dir, "ledger.jsonl")
		a := New(&Config{Identity: IdentityConfig{LedgerPath: led}})
		a.snapshotUILayoutPath(led)
		uiDir := a.uiOverlayDir()
		if err := os.MkdirAll(uiDir, 0o700); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(dir, "target.fifo")
		if err := syscall.Mkfifo(target, 0o600); err != nil {
			t.Fatalf("mkfifo: %v", err)
		}
		link := filepath.Join(uiDir, uiNameFileName)
		if err := os.Symlink(target, link); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		res := runSingleFIFOBounded(t, target, func() any {
			g, o := a.uiNameFromFile()
			return uiNameCallResult{got: g, ok: o}
		}).(uiNameCallResult)
		if res.got != "" || res.ok {
			t.Fatalf("uiNameFromFile(symlink to writerless FIFO) = (%q, %v), want (\"\", false)", res.got, res.ok)
		}
	})
}
