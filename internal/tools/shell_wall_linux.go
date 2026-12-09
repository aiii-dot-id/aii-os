//go:build linux && !android

package tools

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/oswall"
	"golang.org/x/sys/unix"
)

const shellWallSentenceLinux = " Commands run behind the operating system's wall: a place the host keeps is empty there, or refuses with 'Permission denied', and a write outside your home and granted roots fails with 'Read-only file system'. ps and kill reach only the processes your commands started; sudo does not run behind it."

const shellDetachedDescription = " On Linux a process a command starts in a session of its own (setsid, a daemon) can outlive the command's time limit and a stopped turn. If you start one, end it yourself."

func shellWallDescriptionNow(off bool) string {
	if off || !wallKeepsPlaces() {
		return shellDetachedDescription
	}
	return shellWallSentenceLinux + shellDetachedDescription
}

func wallKeepsPlaces() bool { return !shellAccountRoot() }

func wordCheckYields() bool { return wallKeepsPlaces() }

const (
	shellWallNoBubblewrap = "bubblewrap is not installed; your operator can install the bubblewrap package"
	shellWallNoNsenter    = "nsenter is not installed; your operator can install the util-linux package"
	shellWallNotBuilt     = "bubblewrap could not build the wall on this host"

	shellWallHoldRefused = "a place the wall keeps, or a folder above it in a granted root, could not be looked at, so the wall that holds it in place was not built"
)

type wallNotBuilt struct {
	observed string
	err      error
	drain    bool
}

func (e *wallNotBuilt) Error() string        { return shellWallNotBuilt + ": " + e.observed }
func (e *wallNotBuilt) Unwrap() error        { return e.err }
func (e *wallNotBuilt) drainsLeftJobs() bool { return e.drain }

const holderReady = "event=walled"

var holderProgram = []string{"/bin/sh", "-c", "echo " + holderReady + "; read _"}

const enterProgram = `cd -- "$1" || exit; shift; exec "$@"`

type shellHolder struct {
	once  sync.Once
	state *holderState
}

type holderState struct {
	mu   sync.Mutex
	cur  *holder
	told map[string]bool

	account func(uid string) (*user.User, error)
}

type holder struct {
	key     string
	cmd     *exec.Cmd
	input   *os.File
	ns      []*os.File
	pidNS   string
	exited  chan struct{}
	refs    int
	retired bool

	mu      sync.Mutex
	reaping bool

	unwatched error

	seams *holderSeams
}

type holderSeams struct {
	observe func(pid int) error
	reaped  func()
	kill    func(pgid int, sig syscall.Signal) error

	leader func() error
}

func (t *ShellTool) holderState() *holderState {
	t.holder.once.Do(func() {
		s := &holderState{told: map[string]bool{}}
		t.holder.state = s
		runtime.AddCleanup(t, func(s *holderState) { s.end() }, s)
	})
	return t.holder.state
}

func (t *ShellTool) behindTheWall(w shellWall, dir, bin string, argv []string) (string, []string, []*os.File, func(), error) {
	s := t.holderState()
	if !wallKeepsPlaces() {
		s.tell("root", "shell.decision", "the shell of an identity run as root is not walled on Linux: it runs as it always has (the operator's ruling of 2026-10-06; docs/KNOWN_LIMITATIONS.md)")
		return bin, argv, nil, func() {}, nil
	}
	nsenter, err := exec.LookPath("nsenter")
	if err != nil {
		s.tell("nsenter", "shell.refusal", "the shell is refused: nsenter (util-linux) is not on this host's PATH, and the shell runs only behind its wall")
		return wallUnavailable(errors.New(shellWallNoNsenter))
	}
	stores, links, err := s.storePlan(t.sandbox)
	if err != nil {
		tellStoreRefusal(err)
		return wallUnavailable(err)
	}

	whole := false
	h, err := s.acquireAsked(t.sandbox, w, stores, links, func(p wallPlan) error {
		if len(p.kept) > 0 || len(p.absent) > 0 {
			for _, line := range append(keptFileLines(t.sandbox, w.kept, p.kept), keptAbsentLines(p.absent)...) {
				s.tell("kept-writable:"+line, "shell.refusal", line)
			}
			return &keptReplaceable{files: p.kept, absent: p.absent}
		}
		whole = p.whole
		return nil
	})
	if err != nil {
		return wallUnavailable(err)
	}
	files := make([]*os.File, 0, len(h.ns))
	for _, f := range h.ns {
		d, err := dupFile(f)
		if err != nil {
			for _, g := range files {
				g.Close()
			}
			s.release(h)
			return wallUnavailable(&wallNotBuilt{observed: err.Error()})
		}
		files = append(files, d)
	}
	wrapped := []string{
		"--user=/proc/self/fd/3", "--mount=/proc/self/fd/4", "--pid=/proc/self/fd/5",
		"--root=/proc/self/fd/6", "--wd=/proc/self/fd/7",

		"--preserve-credentials",
		"--", "/bin/sh", "-c", enterProgram, "sh", dir, bin,
	}
	release := func() {
		for _, f := range files {
			f.Close()
		}
		s.release(h)
	}
	t.notePlanNow(whole)
	return nsenter, append(wrapped, argv...), files, release, nil
}

func wallUnavailable(cause error) (string, []string, []*os.File, func(), error) {
	return "", nil, nil, nil, cause
}

func dupFile(f *os.File) (*os.File, error) {
	fd, err := syscall.Dup(int(f.Fd()))
	if err != nil {
		return nil, err
	}
	syscall.CloseOnExec(fd)
	return os.NewFile(uintptr(fd), f.Name()), nil
}

func (t *ShellTool) endWall() { t.holder.end() }

func (h *shellHolder) end() {
	if h.state != nil {
		h.state.end()
	}
}

func (s *holderState) tell(kind, category, line string) {
	if s.first(kind) {
		logsink.Warn(category, "%s", line)
	}
}

func (s *holderState) tellInfo(kind, category, line string) {
	if s.first(kind) {
		logsink.Info(category, "%s", line)
	}
}

func (s *holderState) first(kind string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	told := s.told[kind]
	s.told[kind] = true
	return !told
}

func (s *holderState) acquire(home string, w shellWall, stores ...string) (*holder, error) {
	return s.acquirePlan(home, w, stores, nil)
}

func (s *holderState) acquirePlan(home string, w shellWall, stores []string, links []storeLink) (*holder, error) {
	return s.acquireAsked(home, w, stores, links, nil)
}

func (s *holderState) acquireAsked(home string, w shellWall, stores []string, links []storeLink, ask func(wallPlan) error) (*holder, error) {
	bwrap, err := oswall.Program()
	if err != nil {
		s.tell("bwrap", "shell.refusal", "the shell is refused: bubblewrap is not installed, and the shell runs only behind its wall (install the bubblewrap package)")
		return nil, errors.New(shellWallNoBubblewrap)
	}
	plan := planWall(home, w, stores, links)
	if plan.err != nil {

		observed := plan.err.Error()
		s.tell("held:"+observed, "shell.refusal", "the shell is refused: "+shellWallHoldRefused+": "+observed)
		return nil, &wallNotBuilt{observed: shellWallHoldRefused + ": " + observed, err: plan.err, drain: true}
	}
	if plan.link != nil {
		tellStoreRefusal(plan.link)
		return nil, plan.link
	}
	if ask != nil {
		if err := ask(plan); err != nil {
			return nil, err
		}
	}
	args, key := plan.args, plan.key
	s.mu.Lock()

	if h := s.cur; h != nil && h.key == key && h.alive() && h.hides(stores) == nil {
		h.refs++
		s.mu.Unlock()
		return h, nil
	}
	s.mu.Unlock()
	for _, in := range layersInsideStores(home, w, stores) {
		s.tell("inside-a-store:"+in[0]+"\x00"+in[1], "shell.decision", storeHidesAPlace(in[0], in[1]))
	}
	h, err := startHolder(bwrap, args, key, w.settings.start())
	if err == nil {

		if unhidden := h.hides(stores); unhidden != nil {
			h.stop()
			err = &wallNotBuilt{observed: unhidden.Error()}
		}
	}
	if err != nil {
		var nb *wallNotBuilt
		observed := err.Error()
		if errors.As(err, &nb) {
			observed = nb.observed
		}
		line := "the shell is refused: bubblewrap could not build its wall: " + observed
		if oswall.UsernsRestricted() && oswall.UsernsDenial(observed) {
			line += "\n" + oswall.ProfileRemedy("the shell")
		}
		s.tell("built:"+observed, "shell.refusal", line)
		return nil, err
	}

	if len(plan.held) > 0 {
		s.tellInfo(storesHoldFolders(plan.held))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur := s.cur; cur != nil && cur.key == key && cur.alive() && cur.hides(stores) == nil {

		h.stop()
		cur.refs++
		return cur, nil
	}
	if old := s.cur; old != nil {

		old.retired = true
		if old.refs == 0 {
			old.stop()
		}
		logsink.Info("shell.start", "the shell's wall was built again for what it now holds; jobs left running in the earlier one end with it")
	}
	h.refs = 1
	s.cur = h
	return h, nil
}

func (s *holderState) release(h *holder) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h.refs--
	if h.retired && h.refs == 0 {
		h.stop()
	}
}

func (s *holderState) end() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.cur; h != nil {
		s.cur = nil
		h.retired = true
		if h.refs == 0 {
			h.stop()
		}
	}
}

func (h *holder) admitted() error {
	h.mu.Lock()
	unwatched, reaping := h.unwatched, h.reaping
	h.mu.Unlock()
	if unwatched != nil {
		return unwatched
	}
	if reaping {
		return errors.New("it ended as it was entered")
	}
	select {
	case <-h.exited:
		return errors.New("it ended as it was entered")
	default:
		return nil
	}
}

func (h *holder) watchFailure() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.unwatched
}

func (h *holder) endWithin(bound time.Duration) bool {
	h.stop()
	select {
	case <-h.exited:
		return true
	case <-time.After(bound):
		return false
	}
}

func (h *holder) alive() bool {
	return h.admitted() == nil
}

func (h *holder) stop() {
	h.input.Close()
	if h.cmd.Process != nil {

		h.mu.Lock()
		if !h.reaping {
			_ = h.killGroup(h.cmd.Process.Pid, syscall.SIGKILL)
		}
		h.mu.Unlock()
		_ = h.killLeader()
	}
	for _, f := range h.ns {
		f.Close()
	}
}

func (h *holder) killLeader() error {
	if h.seams != nil && h.seams.leader != nil {
		return h.seams.leader()
	}
	return h.cmd.Process.Kill()
}

func (h *holder) killGroup(pgid int, sig syscall.Signal) error {
	if h.seams != nil && h.seams.kill != nil {
		return h.seams.kill(pgid, sig)
	}
	return syscall.Kill(-pgid, sig)
}

func (h *holder) observeExit() error {
	if h.seams != nil && h.seams.observe != nil {
		return h.seams.observe(h.cmd.Process.Pid)
	}
	var info unix.Siginfo
	for {
		if err := unix.Waitid(unix.P_PID, h.cmd.Process.Pid, &info, unix.WEXITED|unix.WNOWAIT, nil); err != unix.EINTR {
			return err
		}
	}
}

func (h *holder) wait(waited chan<- error) {
	observed := h.observeExit()
	h.mu.Lock()
	switch {
	case observed == nil:
	case errors.Is(observed, unix.ECHILD):
		h.unwatched = fmt.Errorf("the shell wall's first process could not be watched (%v): it is no child of this process now, so its process group is not signalled", observed)
	default:
		if err := h.killGroup(h.cmd.Process.Pid, syscall.SIGKILL); err != nil {
			h.unwatched = fmt.Errorf("the shell wall's first process could not be watched (%v), and ending its process group failed (%v)", observed, err)
		} else {
			h.unwatched = fmt.Errorf("the shell wall's first process could not be watched (%v); its process group was ended", observed)
		}
	}
	h.reaping = true
	unwatched := h.unwatched
	h.mu.Unlock()
	if unwatched != nil {
		logsink.Error("shell.error", "%v", unwatched)
	}
	err := h.cmd.Wait()
	if h.seams != nil && h.seams.reaped != nil {
		h.seams.reaped()
	}
	waited <- err
	close(h.exited)
}

func ProbeShellWall(home string, settings ShellWallSettings) error {
	if !wallKeepsPlaces() {
		return nil
	}
	if _, err := exec.LookPath("nsenter"); err != nil {
		return errors.New(shellWallNoNsenter)
	}
	probe := &holderState{told: make(map[string]bool)}
	h, err := probe.acquire(home, shellWall{boundary: true, settings: settings})
	if err != nil {
		return err
	}
	probe.release(h)
	probe.end()
	return h.probeEnded(holderEndBound)
}

func startHolder(bwrap string, args []string, key string, within time.Duration) (*holder, error) {
	infoR, infoW, err := os.Pipe()
	if err != nil {
		return nil, &wallNotBuilt{observed: err.Error()}
	}
	defer infoR.Close()
	outR, outW, err := os.Pipe()
	if err != nil {
		infoW.Close()
		return nil, &wallNotBuilt{observed: err.Error()}
	}
	defer outR.Close()
	inR, inW, err := os.Pipe()
	if err != nil {
		infoW.Close()
		outW.Close()
		return nil, &wallNotBuilt{observed: err.Error()}
	}
	stderr := &cappedBuffer{cap: 4096}
	cmd := exec.Command(bwrap, append(args, append([]string{"--"}, holderProgram...)...)...)
	cmd.ExtraFiles = []*os.File{infoW}
	cmd.Stdin = inR
	cmd.Stdout = outW
	cmd.Stderr = stderr

	cmd.Env = []string{"PATH=" + shellPath(runtime.GOOS)}

	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = holderWaitDelay
	err = cmd.Start()
	infoW.Close()
	outW.Close()
	inR.Close()
	if err != nil {
		inW.Close()
		return nil, &wallNotBuilt{observed: err.Error()}
	}
	h := &holder{key: key, cmd: cmd, input: inW, exited: make(chan struct{})}
	waited := make(chan error, 1)
	go h.wait(waited)
	ready := make(chan bool, 1)
	go func() {
		line, _ := bufio.NewReader(outR).ReadString('\n')
		ready <- strings.TrimSpace(line) == holderReady
	}()
	fail := func(why string) (*holder, error) {
		return nil, h.refused(why, stderr, holderEndBound)
	}
	deadline := time.Now().Add(within)
	if err := infoR.SetReadDeadline(deadline); err != nil {
		return fail(err.Error())
	}
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case ok := <-ready:
		if !ok {

			return fail("it ended before the wall was built")
		}
	case <-timer.C:
		return fail(fmt.Sprintf("it was not built within %s", within))
	}
	var info struct {
		ChildPID int `json:"child-pid"`
	}
	err = json.NewDecoder(infoR).Decode(&info)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return fail(fmt.Sprintf("it was not built within %s", within))
	}
	if err != nil || info.ChildPID <= 0 {
		return fail("it did not say which process holds it")
	}
	proc := "/proc/" + strconv.Itoa(info.ChildPID)
	for _, name := range []string{"ns/user", "ns/mnt", "ns/pid", "root", "cwd"} {
		f, err := os.Open(filepath.Join(proc, name))
		if err != nil {
			return fail(err.Error())
		}
		h.ns = append(h.ns, f)
	}
	if h.pidNS, err = os.Readlink(filepath.Join(proc, "ns", "pid")); err != nil {
		return fail(err.Error())
	}

	if err := h.admitted(); err != nil {
		return fail(err.Error())
	}
	return h, nil
}

func (h *holder) refused(why string, stderr *cappedBuffer, bound time.Duration) error {
	if !h.endWithin(bound) {
		return &wallNotBuilt{observed: fmt.Sprintf("%s; its first process did not end within %s", why, bound)}
	}
	if words := strings.TrimSpace(stderr.buf.String()); words != "" {
		why = words
	}
	return &wallNotBuilt{observed: why}
}

func (h *holder) probeEnded(bound time.Duration) error {
	select {
	case <-h.exited:
		return h.watchFailure()
	case <-time.After(bound):
		return fmt.Errorf("the probe's wall did not end within %s", bound)
	}
}

const holderWaitDelay = 2 * time.Second

const holderEndBound = 5 * time.Second

func holderArgs(home string, w shellWall, stores ...string) ([]string, string) {
	plan := planWall(home, w, stores, nil)
	return plan.args, plan.key
}

type wallPlan struct {
	args []string
	key  string
	held [][2]string

	link *storeRefusal

	kept   []string
	absent []string
	whole  bool

	err error
}

func planWall(home string, w shellWall, stores []string, links []storeLink) wallPlan {
	set := w.settings
	view := shellWallView()
	args := []string{
		"--unshare-user", "--unshare-pid",
		"--die-with-parent",

		"--new-session",
		"--info-fd", "3",
	}

	args = append(args, oswall.View(view, !w.boundary)...)
	args = append(args, wallDevices(set.devices())...)
	args = append(args, "--proc", "/proc")
	lp := planLayers(home, w, stores, links)
	if lp.err != nil {
		return wallPlan{err: lp.err}
	}
	if lp.link != nil {
		return wallPlan{link: lp.link}
	}
	layers, writable := lp.layers, lp.writable
	layerArgs, err := oswall.Args(layers, oswall.Shown(view, writable))
	if err != nil {
		return wallPlan{err: err}
	}
	args = append(args, layerArgs...)
	var key strings.Builder
	key.WriteString(strings.Join(args, "\x00"))
	for _, l := range layers {
		if l.Source != "" || insideAKeptFolder(layers, l.Path) {
			continue
		}
		if info, err := os.Lstat(l.Path); err == nil && info.Mode().IsRegular() {
			if st, ok := info.Sys().(*syscall.Stat_t); ok {
				fmt.Fprintf(&key, "\x00%s=%d:%d", l.Path, st.Dev, st.Ino)
			}
		}
	}
	return wallPlan{args: args, key: key.String(), held: lp.held, link: lp.link,
		kept:   keptFilesAKeptPlaceNames(w.kept, keptFilesWritable(layers, !w.boundary)),
		absent: keptFilesAKeptPlaceNames(w.kept, keptAbsentWritable(layers, !w.boundary)),
		whole:  placeHiddenWhole(layers, configurationFolderOf(w.kept))}
}

func shellLayers(home string, w shellWall, stores ...string) (layers []oswall.Layer, writable []string) {
	p := planLayers(home, w, stores, nil)
	return p.layers, p.writable
}

type layerPlan struct {
	layers   []oswall.Layer
	writable []string
	held     [][2]string
	link     *storeRefusal
	err      error
}

func planLayers(home string, w shellWall, stores []string, links []storeLink) layerPlan {
	var layers []oswall.Layer
	var writable []string

	var grants, own []string
	if w.boundary {
		mine := len(shellWallTemp) + 1
		for i, p := range append(append(slices.Clone(shellWallTemp), home), w.roots...) {
			if p == "" || !filepath.IsAbs(p) {
				continue
			}
			p = firewall.ResolvePath(p)
			layers = append(layers, oswall.Bind(p, true))
			writable = append(writable, p)
			if i < mine {
				own = append(own, p)
			} else {
				grants = append(grants, p)
			}
		}
	}
	for _, r := range resolvedPlaces(w.kept) {

		if r.Path == processTable {
			continue
		}
		for _, p := range stemPlaces(r) {
			if r.ReadOpen {
				layers = append(layers, oswall.Bind(p, false))
				continue
			}
			layers = append(layers, oswall.Mask(p))
		}
		for _, e := range r.Except {
			if oswall.ExceptionInPlace(r.Path, e) {
				layers = append(layers, oswall.Bind(e, true))
			}
		}
	}
	layers = wholeDirectories(layers, writable)

	open := slices.Clone(layers)
	layers = hideCredentialStores(layers, stores)
	unheld := slices.Clone(layers)
	layers, held, err := holdTheWall(layers, writable, stores)
	if err != nil {
		return layerPlan{err: err}
	}
	oswall.Sort(layers)
	maskModes(layers)
	link := linkTheShellCouldRemove(layers, open, links, oswall.Shown(shellWallView(), writable))
	if link != nil {

		at, _, _ := strings.Cut(link.data, "\x00")
		link = link.withGrant(grantOverLink(unheld, grants, own, filepath.Dir(at)))
	}
	return layerPlan{layers: layers, writable: writable, held: held, link: link}
}

func holdTheWall(layers []oswall.Layer, writable, stores []string) ([]oswall.Layer, [][2]string, error) {
	n := len(layers)
	layers, held := heldAboveStores(layers, stores)
	layers, err := heldFolders(layers, writable)
	if err != nil {
		return layers, nil, err
	}
	bound := map[string]bool{}
	for _, l := range layers[n:] {
		if bound[l.Path] {
			return layers, nil, fmt.Errorf("%s: held twice", l.Path)
		}
		bound[l.Path] = true
	}
	return layers, held, nil
}

func heldFolders(layers []oswall.Layer, writable []string) ([]oswall.Layer, error) {
	at := map[string]bool{}
	for _, l := range layers {
		at[l.Path] = true
	}
	var held []oswall.Layer
	for _, l := range layers {
		if l.Path == "" || (l.Source != "" && l.Write) {
			continue
		}
		for _, w := range writable {
			if !oswall.Below(w, l.Path) {
				continue
			}
			if _, err := os.Lstat(l.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return layers, fmt.Errorf("%s: %w", l.Path, err)
			}
			for d := filepath.Dir(l.Path); oswall.Below(w, d); d = filepath.Dir(d) {
				if at[d] {
					continue
				}
				info, err := os.Lstat(d)
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				if err != nil {
					return layers, fmt.Errorf("%s: %w", d, err)
				}
				if info.Mode()&fs.ModeSymlink != 0 {

					break
				}
				if !info.IsDir() {
					return layers, fmt.Errorf("%s: not a folder where a kept place lies under it", d)
				}
				if nearest := nearestAbove(layers, d); nearest == nil || nearest.Source == "" || !nearest.Write {
					continue
				}
				at[d] = true
				held = append(held, oswall.Bind(d, true))
			}
		}
	}
	return append(layers, held...), nil
}

func nearestAbove(layers []oswall.Layer, path string) *oswall.Layer {
	var deepest *oswall.Layer
	for i := range layers {
		l := &layers[i]
		if oswall.Below(l.Path, path) && (deepest == nil || oswall.Below(deepest.Path, l.Path)) {
			deepest = l
		}
	}
	return deepest
}

func insideAKeptFolder(layers []oswall.Layer, path string) bool {
	above, ok := effectiveLayer(layers, filepath.Dir(path))
	return ok && above.Source == "" && above.Mode != ""
}

func maskModes(layers []oswall.Layer) {
	placed := func(l oswall.Layer) bool {
		if l.Source != "" {
			_, err := os.Stat(l.Source)
			return err == nil
		}
		info, err := os.Lstat(l.Path)
		return err == nil && (info.IsDir() || info.Mode().IsRegular())
	}
	for i := range layers {
		l := &layers[i]
		if l.Source != "" {
			continue
		}
		if info, err := os.Lstat(l.Path); err != nil || !info.IsDir() {
			continue
		}
		l.Mode = "0000"
		for _, in := range layers {
			if oswall.Below(l.Path, in.Path) && placed(in) {
				l.Mode = "0111"
				break
			}
		}
	}
}

func wholeDirectories(layers []oswall.Layer, writable []string) []oswall.Layer {
	masked := map[string]bool{}
	byDir := map[string][]string{}
	for _, l := range layers {
		if l.Source != "" {
			continue
		}
		if info, err := os.Lstat(l.Path); err == nil && info.Mode().IsRegular() {
			masked[l.Path] = true
			byDir[filepath.Dir(l.Path)] = append(byDir[filepath.Dir(l.Path)], l.Path)
		}
	}
	whole := map[string]bool{}
	for dir := range byDir {
		if dir == "/" || masked[dir] {
			continue
		}
		above := false
		for _, w := range writable {
			above = above || oswall.Within(dir, w)
		}
		for _, l := range layers {

			above = above || l.Source != "" && oswall.Below(dir, l.Path)
		}
		if above {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) == 0 {
			continue
		}
		all := true
		for _, e := range entries {
			all = all && masked[filepath.Join(dir, e.Name())]
		}
		if all {
			whole[dir] = true
		}
	}
	if len(whole) == 0 {
		return layers
	}
	out := layers[:0:0]
	for _, l := range layers {
		if l.Source == "" && whole[filepath.Dir(l.Path)] && masked[l.Path] {
			continue
		}
		out = append(out, l)
	}
	for dir := range whole {
		out = append(out, oswall.Mask(dir))
	}
	return out
}

const processTable = "/proc"

func resolvedPlaces(rules []*firewall.Rule) []*firewall.Rule {
	out := make([]*firewall.Rule, 0, len(rules))
	for _, r := range rules {
		if r == nil || r.Path == "" || !filepath.IsAbs(r.Path) {
			continue
		}
		c := *r
		c.Path = firewall.ResolvePath(r.Path)
		if r.Stem {
			c.Path = firewall.ResolveSlot(r.Path)
		}
		c.Except = nil
		for _, e := range r.Except {
			if e == "" || r.Stem {
				continue
			}
			if x := firewall.ResolveSlot(e); oswall.Below(c.Path, x) {
				c.Except = append(c.Except, x)
			}
		}
		out = append(out, &c)
	}
	return out
}

func stemPlaces(r *firewall.Rule) []string {
	if !r.Stem {
		return []string{r.Path}
	}
	dir, prefix := filepath.Split(r.Path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), prefix) {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

func wallDevices(nodes []string) []string {
	args := []string{"--tmpfs", "/dev"}
	for _, n := range nodes {
		if !filepath.IsAbs(n) || !oswall.Within("/dev", filepath.Clean(n)) || filepath.Clean(n) == "/dev" {
			continue
		}
		n = filepath.Clean(n)
		if info, err := os.Stat(n); err == nil && info.Mode()&os.ModeCharDevice != 0 {
			args = append(args, "--dev-bind", n, n)
		}
	}
	return append(args,
		"--tmpfs", "/dev/shm",
		"--symlink", "/proc/self/fd", "/dev/fd",
		"--symlink", "/proc/self/fd/0", "/dev/stdin",
		"--symlink", "/proc/self/fd/1", "/dev/stdout",
		"--symlink", "/proc/self/fd/2", "/dev/stderr",
		"--remount-ro", "/dev")
}

func shellWallView() []string { return []string{"/"} }

var shellWallTemp = []string{"/tmp", "/var/tmp"}

func DefaultShellWallDevices() []string {
	return []string{"/dev/null", "/dev/zero", "/dev/full", "/dev/random", "/dev/urandom", "/dev/tty"}
}

func (s ShellWallSettings) devices() []string {
	devices := DefaultShellWallDevices()
	for _, d := range s.Devices {
		if !slices.Contains(devices, d) {
			devices = append(devices, d)
		}
	}
	return devices
}

func (s ShellWallSettings) start() time.Duration { return oswall.StartWait(s.StartSeconds) }

const (
	shellDetachedAsked = "Linux: the host asked this command's process group to end. A process the command started in a session of its own (setsid, a daemon) is outside that group and may still be running."
	shellDetachedNote  = "Linux: a process the command started in a session of its own (setsid, a daemon) may still be running."
)

func shellWallFloorClause() string { return shellWallFloorClauseForUID(os.Geteuid()) }

func shellWallFloorClauseForUID(euid int) string {
	if euid == 0 {
		return "Because this identity runs as root on Linux, your shell has no operating-system wall (only the best-effort command-text check) and no network rule"
	}
	return "Your shell runs behind bubblewrap, which restricts file access and has no network rule"
}

func nativePluginFloorClause() string   { return unixNativePluginBrokerClause }
func nativePluginFloorSentence() string { return unixNativePluginBrokerSentence }
