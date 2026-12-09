package compressvfs

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"testing"
	"time"
)

func freshScanFixture(t *testing.T) (*memoryFile, *container, []byte) {
	t.Helper()
	f := &memoryFile{}
	w := testContainer(t, f)
	body := make([]byte, 256*1024)
	_, err := rand.New(rand.NewSource(501)).Read(body)
	if err != nil {
		t.Fatal(err)
	}
	if err = w.write(body, 0); err != nil {
		t.Fatal(err)
	}
	if err = w.sync(0); err != nil {
		t.Fatal(err)
	}
	return f, w, body
}

func TestFreshIndexScanRejectsCommittedDamage(t *testing.T) {
	f, w, _ := freshScanFixture(t)
	cases := []struct {
		name   string
		change func([]byte) []byte
	}{
		{"crc-at-first-page", func(v []byte) []byte { v[w.blocks[0].offset+recordHeaderSize+7] ^= 1; return v }},
		{"crc-at-last-page", func(v []byte) []byte { v[w.blocks[63].offset+recordHeaderSize+9] ^= 1; return v }},
		{"committed-end-truncated", func(v []byte) []byte { return v[:len(v)-1] }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, err := newContainer(&memoryFile{data: c.change(bytes.Clone(f.data))})
			if err == nil {
				r.close()
				t.Fatal("accepted damaged committed image")
			}
			if !errors.Is(err, errCorrupt) {
				t.Fatalf("wrong error class: %v", err)
			}
		})
	}
}

type publishingScanFile struct {
	*memoryFile
	pause    chan struct{}
	ready    chan error
	paused   bool
	bound    int64
	overread bool
	wide     bool
}

func (f *publishingScanFile) read(p []byte, off int64) error {
	if off >= headerSize && len(p) > 8192 {
		f.wide = true
		if off+int64(len(p)) > f.bound {
			f.overread = true
		}
	}
	if off >= headerSize && !f.paused {
		f.paused = true
		close(f.pause)
		select {
		case err := <-f.ready:
			if err != nil {
				return err
			}
		case <-time.After(10 * time.Second):
			return fmt.Errorf("writer stalled")
		}
	}
	return f.memoryFile.read(p, off)
}

func TestFreshIndexScanDuringPublication(t *testing.T) {
	f, w, body := freshScanFixture(t)
	reopened := &publishingScanFile{memoryFile: f, pause: make(chan struct{}), ready: make(chan error, 1), bound: w.durableEnd}
	next := []byte("new committed bytes")
	go func() {
		select {
		case <-reopened.pause:
		case <-time.After(10 * time.Second):
			reopened.ready <- fmt.Errorf("reader stalled")
			return
		}
		err := w.write(next, 0)
		if err == nil {
			err = w.sync(0)
		}
		reopened.ready <- err
	}()
	r := testContainer(t, reopened)
	if !reopened.paused || reopened.overread || !reopened.wide {
		t.Fatal("fresh scan missed publication, crossed a durable boundary, or did not batch its reads")
	}
	copy(body, next)
	got := make([]byte, len(body))
	if err := r.read(got, 0); err != nil || !bytes.Equal(got, body) {
		t.Fatalf("reader lost published bytes: %v", err)
	}
}

type failingReadAheadFile struct {
	*memoryFile
	wideFailures int
}

func (f *failingReadAheadFile) read(p []byte, off int64) error {
	if off >= headerSize && len(p) > 8192 {
		f.wideFailures++
		return errInjected
	}
	return f.memoryFile.read(p, off)
}

func TestFreshIndexScanRetriesExactRange(t *testing.T) {
	f, _, want := freshScanFixture(t)
	p := &failingReadAheadFile{memoryFile: f}
	r := testContainer(t, p)
	got := make([]byte, len(want))
	if err := r.read(got, 0); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("valid exact-range read lost: %v", err)
	}
	if p.wideFailures == 0 {
		t.Fatal("fresh scan made no speculative reads to retry")
	}
}
