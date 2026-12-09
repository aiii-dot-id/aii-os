//go:build (darwin && !ios) || (linux && !android) || windows

package main

import (
	"bytes"
	"io"
	"os/exec"
	"strings"
	"sync"
)

func runInit(cmd *exec.Cmd) (notes []string, out []byte, err error) {
	var all lockedBuffer
	var errs bytes.Buffer
	cmd.Stdout = &all
	cmd.Stderr = io.MultiWriter(&all, &errs)
	err = cmd.Run()
	for _, line := range strings.Split(errs.String(), "\n") {
		if note, ok := strings.CutPrefix(strings.TrimSpace(line), "note:"); ok && strings.TrimSpace(note) != "" {
			notes = append(notes, strings.TrimSpace(note))
		}
	}
	return notes, all.Bytes(), err
}

func showNotes(notes []string) {
	if len(notes) == 0 {
		return
	}
	tellStarted("AII OS", strings.Join(notes, "\n"))
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.buf.Bytes()...)
}
