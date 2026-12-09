//go:build unix

package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/aiii-dot-id/aii-os/test/scopedecide/engines"
	"github.com/aiii-dot-id/aii-os/test/scopedecide/execution"
	"github.com/aiii-dot-id/aii-os/test/scopedecide/plan"
	"github.com/aiii-dot-id/aii-os/test/scopedecide/weights"
)

var calls = map[string]func(args []string, stdout, stderr io.Writer) int{
	"mkrun":              mkrun,
	"cleanup":            cleanup,
	"clear-left":         clearLeft,
	"discover":           discover,
	"split":              split,
	"browser-pick":       browserPick,
	"elsewhere":          elsewhere,
	"finder":             finder,
	"packages":           packagesCall,
	"rest":               rest,
	"importpath":         importPath,
	"module":             moduleCall,
	"need":               need,
	"seal":               seal,
	"produced":           produced,
	"plan":               plan.Main,
	"execution":          execution.Main,
	"weights":            weights.Main,
	"engines":            engines.Main,
	"host":               hostCall,
	"toolchain":          toolchain,
	"private":            private,
	"answered":           answered,
	"alive":              alive,
	"sweep-ready":        sweepReady,
	"retain":             retain,
	"shards":             shards,
	"scopes":             scopes,
	"job":                job,
	"self-test":          selfTest,
	"subreaper-measured": subreaperMeasured,
}

func main() {
	if len(os.Args) < 2 {
		usage(os.Stderr)
		os.Exit(2)
	}
	call, ok := calls[os.Args[1]]
	if !ok {
		usage(os.Stderr)
		os.Exit(2)
	}
	if refCalls[os.Args[1]] {

		fd3 := os.NewFile(3, "descriptor 3")
		if _, err := fd3.Stat(); err != nil {
			say(os.Stderr, "%s writes its ref on descriptor 3, and the runner opened none: %v", os.Args[1], err)
			os.Exit(2)
		}
		refOut = fd3
	}
	os.Exit(call(os.Args[2:], os.Stdout, os.Stderr))
}

var refCalls = map[string]bool{"shards": true, "job": true}

var refOut io.Writer = noRefOut{}

type noRefOut struct{}

func (noRefOut) Write([]byte) (int, error) {
	return 0, errors.New("no descriptor was opened for the ref")
}

func usage(stderr io.Writer) {
	fmt.Fprintln(stderr, "usage: scopedecide mkrun TMPDIR | cleanup RUN_DIR DEV:INO RC COMPLETE RETAINED | cleanup -early RUN_DIR DEV:INO")
}

func say(stderr io.Writer, format string, a ...any) {
	fmt.Fprintf(stderr, "test scope: "+format+"\n", a...)
}
