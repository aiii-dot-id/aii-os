//go:build !windows

package tools

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestShellOutputIsCappedWithTypedTruncation(t *testing.T) {
	r := NewRegistry(t.TempDir(), nil, Timeouts{})
	res, err := r.Execute(context.Background(), "shell", map[string]any{
		"command": `i=0; while [ $i -lt 8000 ]; do echo xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx; i=$((i+1)); done`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated {
		t.Fatal("a ~480KB output was not reported truncated")
	}
	if len(res.Output) > shellOutputCap+256 {
		t.Fatalf("output length %d exceeds the cap — retention is not bounded", len(res.Output))
	}
	const line = "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx\n"
	body := strings.Repeat(line, 8000)
	wantTrailer := fmt.Sprintf("\n[output capped at %d bytes; %d more bytes were produced and discarded]", shellOutputCap, len(body)-shellOutputCap)
	if res.Trailer != wantTrailer || res.Output != body[:shellOutputCap]+wantTrailer {
		t.Fatalf("expected exactly %d captured command bytes and trailer %q, got %d output bytes and trailer %q", shellOutputCap, wantTrailer, len(res.Output), res.Trailer)
	}
}
