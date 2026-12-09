//go:build unix

package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"

	"github.com/aiii-dot-id/aii-os/test/scopedecide/opener"
)

func retain(args []string, stdout, stderr io.Writer) int {
	if len(args) != 4 {
		usage(stderr)
		return 2
	}
	runDir, root, scope, rc := args[0], args[1], args[2], args[3]
	capture, err := freshCapture(root)
	if err != nil {
		say(stderr, "incomplete diagnostic capture: %s: %v", filepath.Join(root, "capture.*"), err)
		return 1
	}
	fail := func(why string, a ...any) int {
		if why == "" {
			say(stderr, "incomplete diagnostic capture: %s", capture)
		} else {
			say(stderr, "incomplete diagnostic capture: %s: "+why, append([]any{capture}, a...)...)
		}
		return 1
	}
	if err := os.WriteFile(filepath.Join(capture, "scope"), []byte(scope+"\n"), 0o600); err != nil {
		return fail("")
	}
	if err := os.WriteFile(filepath.Join(capture, "scope-exit"), []byte(rc+"\n"), 0o600); err != nil {
		return fail("")
	}

	var list bytes.Buffer
	kept, lost, walkErr := keptEvidence(runDir, scope)
	for _, name := range kept {
		list.WriteString(name + "\x00")
	}
	listPath := filepath.Join(capture, ".retain-list")
	if walkErr != nil || os.WriteFile(listPath, list.Bytes(), 0o600) != nil {
		return fail("")
	}
	if seamOn("retain-list-lost") {
		os.Rename(listPath, listPath+".gone")
	}
	plantListCut(listPath, list.Bytes())

	made := sha256.Sum256(list.Bytes())
	back, err := opener.Read(listPath, opener.Digest(hex.EncodeToString(made[:])))
	if err != nil {
		return fail("its list read back is not the list made: %v", err)
	}
	raw := back.Bytes()
	names := strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
	if len(raw) == 0 {
		names = nil
	}
	listed := strings.Count(string(raw), "\x00")
	copied := 0
	failOn := seamValue("retain-copy-fails-on")
	for _, name := range names {
		if err := copyPreserving(filepath.Join(runDir, name), filepath.Join(capture, name), failOn); err != nil {
			return fail("")
		}
		copied++
	}
	if copied != listed {
		return fail("%d of %d listed files copied", copied, listed)
	}

	if len(lost) > 0 {
		return fail("the log of %s is gone beside its exit record, so its output is lost", strings.Join(lost, ", "))
	}
	if err := os.WriteFile(filepath.Join(capture, ".retained-complete"), nil, 0o600); err != nil {
		return fail("")
	}
	return 0
}

func keptEvidence(runDir, scope string) (kept, lost []string, err error) {
	raw, err := readRegister(filepath.Join(runDir, jobLogsName))
	if err != nil {
		return nil, nil, err
	}
	logs, err := parseJobLogs(raw)
	if err != nil {
		return nil, nil, err
	}
	named := scopeEvidence(scope)
	for _, log := range logs {
		if err := evidenceName(log); err != nil {
			return nil, nil, fmt.Errorf("its register of jobs names %q: %v", log, err)
		}
		named = append(named, log, log+".rc")
	}
	present := map[string]bool{}
	for _, name := range named {
		if _, seen := present[name]; seen {
			continue
		}
		there, err := evidenceThere(runDir, name)
		if err != nil {
			return nil, nil, err
		}
		present[name] = there
		if there {
			kept = append(kept, "./"+name)
		}
	}
	for _, log := range logs {
		if present[log+".rc"] && !present[log] && !slices.Contains(lost, log) {
			lost = append(lost, log)
		}
	}
	sort.Strings(kept)
	sort.Strings(lost)
	return kept, lost, nil
}

func scopeEvidence(scope string) []string {
	switch scope {
	case "browser":
		return []string{"browser-jobs", "browser-logs"}
	case "rest":
		return []string{"rest-logs"}
	case "reference", "parallel", "all":
		return nil
	}
	if scope == "" || strings.ContainsAny(scope, "/\x00") || strings.HasPrefix(scope, ".") {
		return nil
	}
	return []string{scope + "-plan/jobs", scope + "-plan/scope-logs"}
}

func evidenceName(name string) error {
	if name == "" || filepath.IsAbs(name) || filepath.Clean(name) != name {
		return errors.New("not a clean path below run_dir")
	}
	parts := strings.Split(name, "/")
	for _, part := range parts {
		if part == ".." {
			return errors.New("not a path below run_dir")
		}
	}
	if parts[0] == "tmp" || parts[0] == genesisName || strings.HasPrefix(parts[0], ".") {
		return fmt.Errorf("%s is not the runner's evidence", parts[0])
	}
	return nil
}

func evidenceThere(runDir, name string) (bool, error) {
	parts := strings.Split(name, "/")
	p := runDir
	for i, part := range parts {
		p = filepath.Join(p, part)
		fi, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if i < len(parts)-1 && !fi.IsDir() {
			return false, fmt.Errorf("%s, on the way to the evidence %s, is not a folder", p, name)
		}
		if i == len(parts)-1 && !fi.Mode().IsRegular() {
			return false, fmt.Errorf("the evidence %s is not a regular file", p)
		}
	}
	return true, nil
}

func readRegister(path string) ([]byte, error) {
	reg, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer reg.Close()
	fi, err := reg.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("its register of jobs is not a regular file (%v)", err)
	}
	return io.ReadAll(reg)
}

func freshCapture(root string) (string, error) {
	const letters = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	for try := 0; try < 16; try++ {
		var b [8]byte
		if _, err := io.ReadFull(rand.Reader, b[:]); err != nil {
			return "", err
		}
		for i := range b {
			b[i] = letters[int(b[i])%len(letters)]
		}
		p := filepath.Join(root, "capture."+string(b[:]))
		err := os.Mkdir(p, 0o700)
		if err == nil {
			return p, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
	}
	return "", errors.New("no fresh capture could be made")
}

func plantListCut(listPath string, made []byte) {
	switch seamValue("retain-list-cut") {
	case "last":
		cut := bytes.TrimSuffix(made, []byte{0})
		if i := bytes.LastIndexByte(cut, 0); i >= 0 {
			cut = cut[:i+1]
		} else {
			cut = nil
		}
		os.WriteFile(listPath, cut, 0o600)
	case "all":
		os.WriteFile(listPath, nil, 0o600)
	}
}

func copyPreserving(src, dst, failOn string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	in, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a file to copy (%v)", src, err)
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fi.Mode().Perm())
	if err != nil {
		return err
	}
	n, err := io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if n != fi.Size() {
		return fmt.Errorf("%s: %d of %d bytes copied", src, n, fi.Size())
	}
	if err := os.Chtimes(dst, fi.ModTime(), fi.ModTime()); err != nil {
		return err
	}
	if failOn != "" && n == int64(len(failOn)+1) {
		if raw, err := os.ReadFile(dst); err == nil && string(raw) == failOn+"\n" {
			return errors.New("planted")
		}
	}
	return nil
}
