//go:build acceptance && linux

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	maxChildLogBytes = 64 << 10
	childKillGrace   = 3 * time.Second
)

type boundedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if rem := maxChildLogBytes - b.buf.Len(); rem > 0 {
		if len(p) > rem {
			b.buf.Write(p[:rem])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *boundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(b.buf.String())
}

type ownedChild struct {
	pid           int
	done          chan struct{}
	waitErr       error
	out           *boundedBuffer
	wantBinarySHA string
	verifiedStat  os.FileInfo
}

func originHostPort(origin string) (string, netip.Addr, uint16, error) {
	u, err := url.Parse(origin)
	if err != nil {
		return "", netip.Addr{}, 0, err
	}
	host, portStr, err := net.SplitHostPort(u.Host)
	if err != nil {
		return "", netip.Addr{}, 0, err
	}
	p, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil || p == 0 {
		return "", netip.Addr{}, 0, fmt.Errorf("invalid port in %q", origin)
	}
	if host == "localhost" {
		host = "127.0.0.1"
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return "", netip.Addr{}, 0, fmt.Errorf("invalid loopback address %q: %w", host, err)
	}
	return net.JoinHostPort(addr.String(), portStr), addr, uint16(p), nil
}

func checkEndpointFree(origin string) error {
	hostPort, addr, port, err := originHostPort(origin)
	if err != nil {
		return err
	}
	if inodes, err := listeningInodes(addr, port); err == nil && len(inodes) > 0 {
		return fmt.Errorf("endpoint %s is already occupied", hostPort)
	}
	ln, err := net.Listen("tcp", hostPort)
	if err != nil {
		return fmt.Errorf("endpoint %s is already occupied: %w", hostPort, err)
	}
	_ = ln.Close()
	return nil
}

func hashOpenRegularFile(path string) (string, os.FileInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", nil, fmt.Errorf("open candidate binary: %w", err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", nil, fmt.Errorf("stat candidate binary: %w", err)
	}
	if !st.Mode().IsRegular() {
		return "", nil, fmt.Errorf("candidate binary must be a regular file")
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", nil, fmt.Errorf("hash candidate binary: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), st, nil
}

func startOwnedChild(binary, wantBinarySHA, slotDir, cfgPath string) (*ownedChild, error) {
	gotSHA, st, err := hashOpenRegularFile(binary)
	if err != nil {
		return nil, err
	}
	if wantBinarySHA != "" && gotSHA != wantBinarySHA {
		return nil, fmt.Errorf("candidate binary SHA-256 %s changed from bound %s", gotSHA, wantBinarySHA)
	}
	cmd := exec.Command(binary, "-dir", slotDir, "-config", cfgPath)
	cmd.Dir = slotDir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out := &boundedBuffer{}
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start candidate child: %w", err)
	}
	ch := &ownedChild{
		pid:           cmd.Process.Pid,
		done:          make(chan struct{}),
		out:           out,
		wantBinarySHA: wantBinarySHA,
		verifiedStat:  st,
	}
	go func() {
		ch.waitErr = cmd.Wait()
		close(ch.done)
	}()
	return ch, nil
}

func (c *ownedChild) leaderReaped() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

func pgidGone(pid int) bool {
	return errors.Is(syscall.Kill(-pid, 0), syscall.ESRCH)
}

func (c *ownedChild) waitGroupGone(bound time.Duration) bool {
	deadline := time.Now().Add(bound)
	for {
		if c.leaderReaped() && pgidGone(c.pid) {
			return true
		}
		if !time.Now().Before(deadline) {
			return c.leaderReaped() && pgidGone(c.pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (c *ownedChild) waitExit(timeout time.Duration) (bool, error) {
	if c == nil {
		return true, nil
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-c.done:
		return true, c.waitErr
	case <-timer.C:
		return false, nil
	}
}

func (c *ownedChild) stop(grace time.Duration) error {
	if c == nil {
		return nil
	}
	if c.leaderReaped() && pgidGone(c.pid) {
		return nil
	}
	_ = syscall.Kill(-c.pid, syscall.SIGTERM)
	if c.waitGroupGone(grace) {
		return nil
	}
	_ = syscall.Kill(-c.pid, syscall.SIGKILL)
	if c.waitGroupGone(childKillGrace) {
		return nil
	}
	return fmt.Errorf("owned child process group %d did not exit within bounded teardown", c.pid)
}

func verifyChildExecutable(pid int, wantStat os.FileInfo, wantSHA string) error {
	exePath := fmt.Sprintf("/proc/%d/exe", pid)
	gotSHA, exeStat, err := hashOpenRegularFile(exePath)
	if err != nil {
		return fmt.Errorf("verify child pid %d executable: %w", pid, err)
	}
	if wantStat != nil && !os.SameFile(wantStat, exeStat) {
		return fmt.Errorf("child pid %d executable inode differs from verified binary", pid)
	}
	if wantSHA != "" && gotSHA != wantSHA {
		return fmt.Errorf("child pid %d executable candidate binary SHA-256 %s differs from bound %s", pid, gotSHA, wantSHA)
	}
	return nil
}

func waitEndpointOwned(ctx context.Context, origin string, child *ownedChild) error {
	hostPort, addr, port, err := originHostPort(origin)
	if err != nil {
		return err
	}
	tick := time.NewTicker(15 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-child.done:
			detail := child.out.String()
			if detail != "" {
				return fmt.Errorf("candidate child %d exited before listening on %s (%v): %s", child.pid, hostPort, child.waitErr, detail)
			}
			return fmt.Errorf("candidate child %d exited before listening on %s: %v", child.pid, hostPort, child.waitErr)
		default:
		}
		if ok, err := pidOwnsListeningSocket(child.pid, addr, port); err == nil && ok {
			return verifyChildExecutable(child.pid, child.verifiedStat, child.wantBinarySHA)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("endpoint %s was not owned by child pid %d: %w", hostPort, child.pid, ctx.Err())
		case <-tick.C:
		}
	}
}

func pidOwnsListeningSocket(pid int, addr netip.Addr, port uint16) (bool, error) {
	inodes, err := listeningInodes(addr, port)
	if err != nil || len(inodes) == 0 {
		return false, err
	}
	entries, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", pid))
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		link, err := os.Readlink(filepath.Join(fmt.Sprintf("/proc/%d/fd", pid), e.Name()))
		if err != nil {
			continue
		}
		if strings.HasPrefix(link, "socket:[") && strings.HasSuffix(link, "]") {
			inode := link[len("socket:[") : len(link)-1]
			if inodes[inode] {
				return true, nil
			}
		}
	}
	return false, nil
}

func listeningInodes(addr netip.Addr, port uint16) (map[string]bool, error) {
	procFile := "/proc/net/tcp"
	if addr.Is6() {
		procFile = "/proc/net/tcp6"
	}
	f, err := os.Open(procFile)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	inodes := map[string]bool{}
	sc := bufio.NewScanner(f)
	for lineNo := 0; sc.Scan(); lineNo++ {
		if lineNo == 0 {
			continue
		}
		fields := strings.Fields(sc.Text())
		if len(fields) < 10 || fields[3] != "0A" {
			continue
		}
		localAddr, localPort, err := parseProcNetAddr(fields[1], addr.Is6())
		if err != nil || localPort != port {
			continue
		}
		if localAddr == addr || localAddr.IsUnspecified() {
			inodes[fields[9]] = true
		}
	}
	return inodes, sc.Err()
}

func parseProcNetAddr(raw string, is6 bool) (netip.Addr, uint16, error) {
	parts := strings.Split(raw, ":")
	if len(parts) != 2 {
		return netip.Addr{}, 0, errors.New("malformed proc net address")
	}
	p, err := strconv.ParseUint(parts[1], 16, 16)
	if err != nil {
		return netip.Addr{}, 0, err
	}
	b, err := hex.DecodeString(parts[0])
	if err != nil {
		return netip.Addr{}, 0, err
	}
	if !is6 {
		if len(b) != 4 {
			return netip.Addr{}, 0, errors.New("bad ipv4 length")
		}
		var ip [4]byte
		ip[0], ip[1], ip[2], ip[3] = b[3], b[2], b[1], b[0]
		return netip.AddrFrom4(ip), uint16(p), nil
	}
	if len(b) != 16 {
		return netip.Addr{}, 0, errors.New("bad ipv6 length")
	}
	var ip [16]byte
	for i := 0; i < 16; i += 4 {
		ip[i], ip[i+1], ip[i+2], ip[i+3] = b[i+3], b[i+2], b[i+1], b[i]
	}
	return netip.AddrFrom16(ip), uint16(p), nil
}
