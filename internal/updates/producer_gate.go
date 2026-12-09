package updates

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/hostcap"
	"github.com/aiii-dot-id/aii-os/internal/version"
)

var ErrProducerGateClosed = errors.New("witness production is held: the installed program is not shown to be a settled reader")

const producerFloor = "0.2.0"

const (
	versionQueryTime  = 10 * time.Second
	versionDrainTime  = 2 * time.Second
	versionQueryBytes = 4 << 10
)

var versionLine = regexp.MustCompile(`^AII OS v([0-9]+\.[0-9]+\.[0-9]+[0-9A-Za-z.+-]*) \(build [^\n]*\)\n?$`)

type ProducerGate struct {
	dataDir, exePath string

	mu       sync.Mutex
	baseline *producerBaseline

	changed error

	entered func()
}

type producerBaseline struct{ target, hash string }

func NewProducerGate(dataDir string) (*ProducerGate, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("locate the running program: %w", err)
	}
	return &ProducerGate{dataDir: dataDir, exePath: exe}, nil
}

func closed(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrProducerGateClosed, fmt.Sprintf(format, a...))
}

func (g *ProducerGate) Admit(ctx context.Context) error {
	g.mu.Lock()
	admitted, changed := g.baseline != nil, g.changed
	g.mu.Unlock()
	if changed != nil {
		return changed
	}
	if admitted {
		return nil
	}
	if g.entered != nil {
		g.entered()
	}
	if runtime.GOOS == "android" || runtime.GOOS == "ios" {
		return closed("%s has no daemon to ask and no replacement this package owns; producers stay off there", runtime.GOOS)
	}
	if cap := hostcap.Can(hostcap.Subprocess); !cap.Available {
		return closed("this host cannot start the daemon to ask it what it is: %s", cap.Reason)
	}
	tgt, err := targetOf(g.exePath)
	if err != nil {
		return closed("the installed program cannot be resolved: %v", err)
	}
	release, err := lockTarget(tgt)
	if err != nil {
		return closed("the program's update lock is not free: %v", err)
	}
	hash, err := g.check(tgt, "")
	if err != nil {
		release()
		return err
	}

	child, err := startVersion(ctx, tgt.exe)
	release()
	if err != nil {
		return closed("the installed daemon %s could not be started: %v", tgt.exe, err)
	}
	out, err := child.wait()
	if err != nil {
		return closed("the installed daemon %s did not answer -version: %v", tgt.exe, err)
	}
	m := versionLine.FindSubmatch(out)
	if m == nil {
		return closed("the installed daemon %s answered -version with %q, not its version line", tgt.exe, printable(out))
	}
	if v := string(m[1]); version.Compare(v, producerFloor) < 0 {
		return closed("the installed daemon is %s, older than %s, the first reader", v, producerFloor)
	}
	release, err = lockTarget(tgt)
	if err != nil {
		return closed("the program's update lock is not free: %v", err)
	}
	defer release()
	if _, err := g.check(tgt, hash); err != nil {
		return err
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case g.changed != nil:
		return g.changed
	case g.baseline == nil:
		g.baseline = &producerBaseline{target: tgt.path, hash: hash}
	case g.baseline.target != tgt.path || g.baseline.hash != hash:
		g.changed = fmt.Errorf("%w (%w): an admission found the program at %s as %s, and %s as %s was admitted; production stays held until a restart",
			ErrProducerGateClosed, errImageChanged, tgt.path, hash, g.baseline.target, g.baseline.hash)
		return g.changed
	}
	return nil
}

func (g *ProducerGate) Open() error {
	g.mu.Lock()
	b, changed := g.baseline, g.changed
	g.mu.Unlock()
	if changed != nil {
		return changed
	}
	if b == nil {
		return closed("the installed program has not been admitted in this process")
	}
	tgt, err := targetOf(g.exePath)
	if err != nil {
		return closed("the installed program cannot be resolved: %v", err)
	}
	if tgt.path != b.target {
		return g.latch(closed("the program is now %s, not %s, which was admitted; production stays held until a restart", tgt.path, b.target))
	}
	release, err := lockTarget(tgt)
	if err != nil {
		return closed("the program's update lock is not free: %v", err)
	}
	defer release()
	if _, err := g.check(tgt, b.hash); err != nil {
		if errors.Is(err, errImageChanged) {
			return g.latch(err)
		}
		return err
	}
	return nil
}

var errImageChanged = errors.New("image changed")

func (g *ProducerGate) latch(err error) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.changed == nil {
		g.changed = err
	}
	return g.changed
}

func (g *ProducerGate) check(tgt target, want string) (string, error) {
	again, err := targetOf(g.exePath)
	if err != nil || again.path != tgt.path || again.exe != tgt.exe {
		return "", fmt.Errorf("%w (%w): the installed program moved (%s, now %s: %v)", ErrProducerGateClosed, errImageChanged, tgt.path, again.path, err)
	}
	if _, present, err := readClaim(tgt.record); present || err != nil {
		return "", closed("an update of %s is in flight (its record %s stands): %v", tgt.path, tgt.record, err)
	}
	for _, p := range append([]string{tgt.backup}, besideBackups(tgt, updatePending{})...) {
		if _, err := os.Lstat(p); err == nil {
			return "", closed("an update's backup stands beside the program: %s", p)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", closed("whether an update's backup stands beside the program cannot be read: %v", err)
		}
	}

	if tgt.incomplete != "" {
		if _, err := os.Lstat(tgt.incomplete); err == nil {
			return "", closed("this install is incomplete: the files the release ships beside aii are not yet in place (%s)", tgt.incomplete)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", closed("whether this install is complete cannot be read: %v", err)
		}
	}
	if err := requireSettledAt(g.dataDir, g.exePath); err != nil {
		return "", closed("this identity's own update is not settled: %v", err)
	}

	if paths, err := legacyUpdateEntries(g.dataDir); err != nil {
		return "", closed("whether an earlier build's updater files stand in this identity's data directory cannot be read: %v", err)
	} else if len(paths) > 0 {
		return "", closed("an earlier build's updater files stand in this identity's data directory: %s", strings.Join(paths, ", "))
	}
	hash, err := imageHash(tgt.path)
	if err != nil {
		return "", closed("the installed image %s cannot be hashed: %v", tgt.path, err)
	}
	if want != "" && hash != want {
		return "", fmt.Errorf("%w (%w): the installed image changed since it was admitted (now %s); production stays held until a restart", ErrProducerGateClosed, errImageChanged, hash)
	}
	return hash, nil
}

func startVersion(ctx context.Context, exe string) (*versionChild, error) {
	cctx, cancel := context.WithTimeout(ctx, versionQueryTime)
	cmd := exec.CommandContext(cctx, exe, "-version")
	out := &bytes.Buffer{}
	cmd.Stdout = &limitedWriter{w: out, n: versionQueryBytes}

	cmd.WaitDelay = versionDrainTime
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	return &versionChild{cmd: cmd, out: out, cancel: cancel}, nil
}

type versionChild struct {
	cmd    *exec.Cmd
	out    *bytes.Buffer
	cancel context.CancelFunc
}

func (c *versionChild) wait() ([]byte, error) {
	defer c.cancel()
	if err := c.cmd.Wait(); err != nil {
		return nil, err
	}
	if c.out.Len() > versionQueryBytes {
		return nil, fmt.Errorf("its answer is longer than %d bytes", versionQueryBytes)
	}
	return c.out.Bytes(), nil
}

type limitedWriter struct {
	w *bytes.Buffer
	n int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if room := l.n + 1 - l.w.Len(); room > 0 {
		if len(p) > room {
			l.w.Write(p[:room])
		} else {
			l.w.Write(p)
		}
	}
	return len(p), nil
}

func printable(b []byte) string {
	if len(b) > 120 {
		b = b[:120]
	}
	return string(bytes.ToValidUTF8(b, []byte("?")))
}
