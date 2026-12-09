package pluginworker

import (
	"errors"
	"math"
	"testing"
	"time"
)

// leb encodes an unsigned LEB128.
func leb(v uint64) []byte {
	var out []byte
	for {
		b := byte(v & 0x7f)
		v >>= 7
		if v != 0 {
			b |= 0x80
		}
		out = append(out, b)
		if v == 0 {
			return out
		}
	}
}

// wasmWithMemoryMin builds a minimal, valid wasm binary whose only
// section is a memory section declaring one memory with the given
// minimum (in pages).
func wasmWithMemoryMin(min uint64) []byte {
	body := append([]byte{1, 0}, leb(min)...) // count=1, flags=0 (min only), min
	sec := append([]byte{5}, leb(uint64(len(body)))...)
	sec = append(sec, body...)
	return append([]byte("\x00asm\x01\x00\x00\x00"), sec...)
}

// The memory envelope is judged from the module's own memory section,
// before wazero and without matching its prose.
func TestDeclaredMemoryMinimumIsReadStructurally(t *testing.T) {
	for _, tc := range []struct {
		min      uint64
		declared bool
	}{{1, true}, {1024, true}, {65536, true}} {
		got, declared, err := declaredMemoryMinPages(wasmWithMemoryMin(tc.min))
		if err != nil || declared != tc.declared || got != tc.min {
			t.Fatalf("min=%d: got %d/%v/%v", tc.min, got, declared, err)
		}
	}
	if _, declared, err := declaredMemoryMinPages([]byte("\x00asm\x01\x00\x00\x00")); err != nil || declared {
		t.Fatalf("a module with no memory section must report undeclared, got %v/%v", declared, err)
	}
	if _, _, err := declaredMemoryMinPages([]byte("not wasm")); err == nil {
		t.Fatal("garbage must not parse")
	}
}

// A guest declaring more memory than the envelope is refused with the
// TYPED error from OUR check — Load never reaches wazero for it.
func TestAGuestOverTheMemoryEnvelopeIsRefusedTyped(t *testing.T) {
	over := wasmWithMemoryMin(2)                                             // 2 pages
	_, err := Load(t.Context(), over, Config{MemoryMaxBytes: wasmPageBytes}) // envelope: 1 page
	var rl *ResourceLimitError
	if !errors.As(err, &rl) {
		t.Fatalf("want *ResourceLimitError from the structural check, got %v", err)
	}
	if rl.Cause == nil || !contains(rl.Cause.Error(), "declared memory minimum") {
		t.Fatalf("the cause must name the structural finding, got %v", rl.Cause)
	}
}

func contains(s, sub string) bool { return len(s) >= len(sub) && (s == sub || indexOf(s, sub) >= 0) }
func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// runDeclaredMemoryMinPagesBounded runs declaredMemoryMinPages with a tight
// deadline so an infinite backward-wrap loop fails promptly instead of hanging
// the test binary.
func runDeclaredMemoryMinPagesBounded(t *testing.T, wasm []byte) (uint64, bool, error) {
	t.Helper()
	type res struct {
		min      uint64
		declared bool
		err      error
		panicked any
	}
	ch := make(chan res, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				ch <- res{panicked: r}
			}
		}()
		min, declared, err := declaredMemoryMinPages(wasm)
		ch <- res{min: min, declared: declared, err: err}
	}()
	select {
	case r := <-ch:
		if r.panicked != nil {
			t.Fatalf("declaredMemoryMinPages panicked: %v", r.panicked)
		}
		return r.min, r.declared, r.err
	case <-time.After(500 * time.Millisecond):
		t.Fatalf("declaredMemoryMinPages did not terminate within 500ms (infinite wrap loop)")
		return 0, false, nil
	}
}

func wasmWithRawSection(id byte, body []byte) []byte {
	w := append([]byte{}, []byte("\x00asm\x01\x00\x00\x00")...)
	w = append(w, id)
	w = append(w, leb(uint64(len(body)))...)
	return append(w, body...)
}

// A crafted section size whose uint64(pos)+size wraps around 2^64 (or any
// size exceeding the remaining bytes) must be refused, never moving pos
// backwards into a loop, re-reading earlier bytes, or silently succeeding.
func TestDeclaredMemoryMinPagesRejectsWrappingSectionLength(t *testing.T) {
	header := []byte("\x00asm\x01\x00\x00\x00")

	t.Run("non-memory section wrapping back to self", func(t *testing.T) {
		// pos=8: id=0 (pos->9), 10-byte LEB128 size (pos->19).
		// size = 2^64 - 11 makes uint64(19) + size == 8 (self-loop on old code).
		size := uint64(math.MaxUint64) - 10
		wasm := append(append([]byte{}, header...), 0)
		wasm = append(wasm, leb(size)...)
		wasm = append(wasm, 0, 0, 0, 0, 0, 0)
		_, _, err := runDeclaredMemoryMinPagesBounded(t, wasm)
		if err == nil {
			t.Fatal("wrapping non-memory section size must return an error")
		}
	})

	t.Run("non-memory section wrapping to header start", func(t *testing.T) {
		size := uint64(math.MaxUint64) - 18
		wasm := append(append([]byte{}, header...), 0)
		wasm = append(wasm, leb(size)...)
		wasm = append(wasm, make([]byte, 128)...)
		_, _, err := runDeclaredMemoryMinPagesBounded(t, wasm)
		if err == nil {
			t.Fatal("section size wrapping pos to 0 must return an error")
		}
	})

	t.Run("memory section wrapping end backwards", func(t *testing.T) {
		size := uint64(math.MaxUint64) - 10
		wasm := append(append([]byte{}, header...), 5)
		wasm = append(wasm, leb(size)...)
		wasm = append(wasm, 0, 0, 0, 0, 0, 0)
		_, _, err := runDeclaredMemoryMinPagesBounded(t, wasm)
		if err == nil {
			t.Fatal("wrapping memory section size must return an error")
		}
	})

	t.Run("u32 max section size exceeding binary", func(t *testing.T) {
		wasm := append(append([]byte{}, header...), 0)
		wasm = append(wasm, leb(math.MaxUint32)...)
		wasm = append(wasm, 0, 0, 0, 0)
		_, _, err := runDeclaredMemoryMinPagesBounded(t, wasm)
		if err == nil {
			t.Fatal("overrunning u32 section size must return an error")
		}
	})

	t.Run("Load does not hang or panic on wrapping section size", func(t *testing.T) {
		size := uint64(math.MaxUint64) - 10
		wasm := append(append([]byte{}, header...), 0)
		wasm = append(wasm, leb(size)...)
		wasm = append(wasm, 0, 0, 0, 0, 0, 0)
		done := make(chan error, 1)
		go func() {
			_, err := Load(t.Context(), wasm, Config{MemoryMaxBytes: wasmPageBytes})
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("Load must reject crafted wasm with wrapping section size")
			}
			var rl *ResourceLimitError
			if errors.As(err, &rl) {
				t.Fatalf("crafted wrapping section must not be classified as ResourceLimitError, got %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("Load hung on crafted wasm with wrapping section size")
		}
	})
}

// Core wasm32 section sizes, memory counts, and memory limits are u32 LEB128
// values (at most 5 bytes, upper 4 bits of the 5th byte clear). Values past u32
// or carrying overflow bits must fail preflight instead of truncating or
// misclassifying malformed modules.
func TestDeclaredMemoryMinPagesRejectsLEB128Overflow(t *testing.T) {
	header := []byte("\x00asm\x01\x00\x00\x00")
	// 5-byte LEB128 encoding 2^32 (overflows u32: 5th byte has bit 0x10 set).
	overU32 := []byte{0x80, 0x80, 0x80, 0x80, 0x10}
	// 10-byte LEB128 encoding 2^64 (silently truncated to 0 before fix).
	over2p64 := []byte{0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x02}
	// 10-byte LEB128 with all high bits set on 10th byte.
	overHigh := []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f}

	for _, tc := range []struct {
		name string
		wasm []byte
	}{
		{"size=2^32", append(append(append([]byte{}, header...), 0), overU32...)},
		{"size=2^64", append(append(append([]byte{}, header...), 0), over2p64...)},
		{"count=2^32", wasmWithRawSection(5, append(append([]byte{}, overU32...), 0, 1))},
		{"count=2^64", wasmWithRawSection(5, append(append([]byte{}, over2p64...), 0, 1))},
		{"min=2^32", wasmWithRawSection(5, append([]byte{1, 0}, overU32...))},
		{"min=2^64", wasmWithRawSection(5, append([]byte{1, 0}, over2p64...))},
		{"min=0x7f_10th", wasmWithRawSection(5, append([]byte{1, 0}, overHigh...))},
		{"max=2^32", wasmWithRawSection(5, append([]byte{1, 1, 1}, overU32...))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := runDeclaredMemoryMinPagesBounded(t, tc.wasm); err == nil {
				t.Fatalf("%s: expected LEB128 u32 overflow error, got nil", tc.name)
			}
		})
	}

	t.Run("exact MaxUint32 decodes in readULEB32 and is rejected as above wasm32 limit", func(t *testing.T) {
		v, n, err := readULEB32(leb(math.MaxUint32), 0, "memory minimum")
		if err != nil || n != 5 || v != math.MaxUint32 {
			t.Fatalf("readULEB32(MaxUint32): got (%d, %d, %v), want (%d, 5, nil)", v, n, err, uint32(math.MaxUint32))
		}
		if _, _, err := declaredMemoryMinPages(wasmWithMemoryMin(math.MaxUint32)); err == nil || !contains(err.Error(), "wasm32 limit") {
			t.Fatalf("declaredMemoryMinPages(MaxUint32): want wasm32 limit error, got %v", err)
		}
	})
}

// Reads inside the memory section (id 5) must stay strictly within that
// section's declared size, require exact section consumption, reject
// multi-memory count > 1, validate limits flags (0/1), and require max >= min.
func TestDeclaredMemoryMinPagesBoundsAndValidatesMemorySection(t *testing.T) {
	header := []byte("\x00asm\x01\x00\x00\x00")
	// Trailing custom section whose bytes look like (count=1, flags=0, min=5).
	trailing := []byte{0, 4, 1, 0, 5, 0}

	for _, tc := range []struct {
		name string
		sec5 []byte
	}{
		{"empty section 5 before trailing section", []byte{5, 0}},
		{"count only (missing flags)", []byte{5, 1, 1}},
		{"count+flags=0 (missing min)", []byte{5, 2, 1, 0}},
		{"count+flags=1+min (missing max)", []byte{5, 3, 1, 1, 2}},
		{"trailing bytes after count=0", []byte{5, 2, 0, 0}},
		{"trailing bytes after valid memory entry", []byte{5, 4, 1, 0, 2, 0}},
		{"multiple memories count=2", []byte{5, 5, 2, 0, 2, 0, 2}},
		{"invalid limits flag 0x02", []byte{5, 3, 1, 2, 1}},
		{"shared limits flag 0x03", []byte{5, 4, 1, 3, 2, 4}},
		{"invalid limits flag 0xff", []byte{5, 3, 1, 0xff, 1}},
		{"max less than min", []byte{5, 4, 1, 1, 4, 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wasm := append(append([]byte{}, header...), tc.sec5...)
			wasm = append(wasm, trailing...)
			if _, _, err := runDeclaredMemoryMinPagesBounded(t, wasm); err == nil {
				t.Fatalf("%s: expected error, got nil", tc.name)
			}
		})
	}

	t.Run("valid non-memory section before memory section with min and max", func(t *testing.T) {
		wasm := append([]byte{}, header...)
		wasm = append(wasm, 0, 3, 'a', 'b', 'c')
		wasm = append(wasm, 5, 4, 1, 1, 4, 8)
		got, declared, err := declaredMemoryMinPages(wasm)
		if err != nil || !declared || got != 4 {
			t.Fatalf("got (%d, %v, %v), want (4, true, nil)", got, declared, err)
		}
	})

	t.Run("valid memory section with max equal to min", func(t *testing.T) {
		wasm := wasmWithRawSection(5, []byte{1, 1, 4, 4})
		got, declared, err := declaredMemoryMinPages(wasm)
		if err != nil || !declared || got != 4 {
			t.Fatalf("got (%d, %v, %v), want (4, true, nil)", got, declared, err)
		}
	})

	t.Run("memory section count=0 reports undeclared", func(t *testing.T) {
		wasm := wasmWithRawSection(5, []byte{0})
		got, declared, err := declaredMemoryMinPages(wasm)
		if err != nil || declared || got != 0 {
			t.Fatalf("got (%d, %v, %v), want (0, false, nil)", got, declared, err)
		}
	})
}

// Load must keep invalid wasm32 memory declarations on wazero's compile-error
// path rather than returning a typed *ResourceLimitError, while retaining
// *ResourceLimitError for valid wasm32 memory declarations (<= 65536 pages)
// over the configured envelope.
func TestLoadKeepsInvalidMemoryStructureOnCompileErrorPath(t *testing.T) {
	invalidCases := []struct {
		name string
		wasm []byte
	}{
		{
			name: "min exceeds u32",
			wasm: wasmWithMemoryMin(uint64(math.MaxUint32) + 1),
		},
		{
			name: "count=2 memories with first min over cap",
			wasm: wasmWithRawSection(5, []byte{2, 0, 2, 0, 2}),
		},
		{
			name: "max less than min with min over cap",
			wasm: wasmWithRawSection(5, []byte{1, 1, 4, 2}),
		},
		{
			name: "trailing byte inside memory section with min over cap",
			wasm: wasmWithRawSection(5, []byte{1, 0, 2, 0x00}),
		},
		{
			name: "shared memory flag 0x03 with min over cap",
			wasm: wasmWithRawSection(5, []byte{1, 3, 2, 4}),
		},
		{
			name: "min exceeds wasm32 addressing limit (65537 pages)",
			wasm: wasmWithMemoryMin(65537),
		},
		{
			name: "max exceeds wasm32 addressing limit (65537 pages) with min over cap",
			wasm: wasmWithRawSection(5, append([]byte{1, 1, 2}, leb(65537)...)),
		},
		{
			name: "min 70000 exceeds wasm32 addressing limit",
			wasm: wasmWithMemoryMin(70000),
		},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(t.Context(), tc.wasm, Config{MemoryMaxBytes: wasmPageBytes})
			if err == nil {
				t.Fatalf("%s: Load must reject malformed module", tc.name)
			}
			var rl *ResourceLimitError
			if errors.As(err, &rl) {
				t.Fatalf("%s: invalid memory section structure must fail compilation, not ResourceLimitError: %v", tc.name, err)
			}
			if !contains(err.Error(), "compile module") {
				t.Fatalf("%s: want wazero compile error, got %v", tc.name, err)
			}
		})
	}

	t.Run("valid min+max declaration over cap still returns ResourceLimitError", func(t *testing.T) {
		validOver := wasmWithRawSection(5, []byte{1, 1, 2, 4})
		_, err := Load(t.Context(), validOver, Config{MemoryMaxBytes: wasmPageBytes})
		var rl *ResourceLimitError
		if !errors.As(err, &rl) {
			t.Fatalf("want *ResourceLimitError for valid over-cap memory declaration, got %v", err)
		}
		if rl.Cause == nil || !contains(rl.Cause.Error(), "declared memory minimum") {
			t.Fatalf("the cause must name the structural finding, got %v", rl.Cause)
		}
	})

	t.Run("valid wasm32 ceiling (65536 pages) over lower host cap still returns ResourceLimitError", func(t *testing.T) {
		validCeiling := wasmWithMemoryMin(65536)
		_, err := Load(t.Context(), validCeiling, Config{MemoryMaxBytes: wasmPageBytes})
		var rl *ResourceLimitError
		if !errors.As(err, &rl) {
			t.Fatalf("want *ResourceLimitError for valid 65536-page declaration over 1-page cap, got %v", err)
		}
		if rl.Cause == nil || !contains(rl.Cause.Error(), "declared memory minimum") {
			t.Fatalf("the cause must name the structural finding, got %v", rl.Cause)
		}
	})
}
