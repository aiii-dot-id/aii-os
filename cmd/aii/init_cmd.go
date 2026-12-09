package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/app"
	"github.com/aiii-dot-id/aii-os/internal/install"
)

var (
	firstPort   = install.Port
	servingWait = install.ConfiguredStartWait
	initAiiPath = currentAiiPath
)

func currentAiiPath() string {
	p, err := os.Executable()
	if err != nil || p == "" {
		return "aii"
	}
	return p
}

func runInit(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	noStart := fs.Bool("no-start", false, "Create the slot but do not register or start the service")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: aii init [--no-start]\n\nCreates the next identity slot under ~/%s and starts it.\n", install.Dir)
		fs.PrintDefaults()
	}
	if code, done := parseVerbFlags(fs, args); done {
		return code
	}

	root, err := install.Root()
	if err != nil {
		fmt.Fprintln(stderr, "init:", err)
		return 1
	}
	n, err := install.NextSlot(root)
	if err != nil {
		fmt.Fprintln(stderr, "init:", err)
		return 1
	}

	port, err := install.NextFreePort(root, firstPort(n)-1, install.DefaultPortSearchSpan, install.PortFree)
	if err != nil {
		fmt.Fprintln(stderr, "init:", err)
		return 1
	}
	dir, err := install.Create(root, n)
	if err != nil {
		fmt.Fprintln(stderr, "init:", err)
		return 1
	}
	slot := install.SlotName(n)
	if port != install.Port(n) {

		if err := app.SetDashboardPort(install.ConfigPathIn(dir), port); err != nil {
			fmt.Fprintf(stderr, "init: %s is made, but its dashboard could not be moved to the free port %d: %v\n", dir, port, err)
			return 1
		}
	}

	fmt.Fprintf(stdout, "Created %s (dashboard port %d)\n", dir, port)

	if *noStart {
		fmt.Fprintf(stdout, "\nStart it with:\n  %s\n", install.StartCommand(slot, dir))
		fmt.Fprint(stdout, signInWords(initAiiPath(), dir, port, false))
		return 0
	}

	shellErr := checkSlotShell(dir)
	shellNote := func() {
		if shellErr != nil {
			fmt.Fprintf(stderr, "init: shell startup check: %v\n", shellErr)
		}
	}
	started, notes, err := install.Register(slot)
	for _, note := range notes {
		fmt.Fprintln(stderr, "note:", note)
	}
	if err != nil {

		shellNote()
		fmt.Fprintln(stderr, "init:", err)
		fmt.Fprintf(stderr, "\nThe slot is ready. Start it with:\n  %s\n", install.StartCommand(slot, dir))
		return 1
	}
	if !started {
		shellNote()
		fmt.Fprintf(stdout, "\nStart it with:\n  %s\n", install.StartCommand(slot, dir))
		fmt.Fprint(stdout, signInWords(initAiiPath(), dir, port, false))
		return 0
	}

	registerMachineService(stderr)

	var waited bytes.Buffer
	if code := awaitServing("init", slot, dir, port, &waited); code != 0 {
		shellNote()
		_, _ = stderr.Write(waited.Bytes())
		return code
	}
	fmt.Fprintf(stdout, "Started %s%s\n", install.Unit, slot)
	fmt.Fprint(stdout, signInWords(initAiiPath(), dir, port, true))
	if shellErr != nil {
		fmt.Fprintf(stderr, "init: shell startup check: %v\n%s\n", shellErr, shellOffWords)
	}
	return 0
}

func awaitServing(verb, slot, dir string, port int, stderr io.Writer) int {
	var ns *install.NotServingError
	switch err := install.WaitServing(port, dir, servingWait(dir)); {
	case err == nil:
		return 0
	case !errors.As(err, &ns):
		fmt.Fprintf(stderr, "%s: %v\n", verb, err)
		return 1
	case ns.NoProof:
		fmt.Fprintf(stderr, "%s: port %d answers, but aii could not confirm that it is %s%s's dashboard, and something is where an aii from before the update kept its key. "+
			"If that older aii is still running, restart it to finish the update with:\n  aii stop %s\n  aii register %s\n",
			verb, port, install.Unit, slot, slot, slot)
	case ns.Other:
		fmt.Fprintf(stderr, "%s: the service manager started %s%s, but port %d is answered without this identity's proof: another program holds the port.\n"+
			"Move this identity's dashboard to a free port with:\n  aii dashboard-port -dir %s <port>\nthen start it again with:\n  aii register %s\n",
			verb, install.Unit, slot, port, dir, slot)
	default:
		fmt.Fprintf(stderr, "%s: the service manager started %s%s, but this identity did not answer on port %d within %s.\n"+
			"Its log is %s. Once what it names is mended, start it again with:\n  aii register %s\n",
			verb, install.Unit, slot, port, install.Seconds(ns.Within), filepath.Join(dir, "log", "aii.log"), slot)
	}
	return install.ExitNotServing
}

func signInWords(aii, dir string, port int, started bool) string {
	var b strings.Builder
	if started {
		b.WriteString("\n")
		b.WriteString(shellVerbLines(aii, "dashboard-link", dir,
			"To open this slot's dashboard signed in, print a one-time sign-in link (valid for two minutes by default)", true))
		b.WriteString("Open the printed link in your browser; that browser then stays signed in.\n\n")
		fmt.Fprintf(&b, "Over SSH or on a headless machine, forward loopback port %d to your own computer first:\n  ssh -L %d:127.0.0.1:%d <host>\n", port, port, port)
		b.WriteString("Then run the `dashboard-link` command above on this machine and open the printed link in the browser on your own computer.\n\n")
		b.WriteString(shellVerbLines(aii, "dashboard-token", dir,
			"Or print the permanent access token to paste into the Access code box", false))
		return b.String()
	}
	b.WriteString("\n")
	b.WriteString(shellVerbLines(aii, "dashboard-link", dir,
		"Once it runs, print a one-time sign-in link for this slot (valid for two minutes by default)", true))
	fmt.Fprintf(&b, "Open the printed link in your browser (over SSH, forward loopback port %d first with `ssh -L %d:127.0.0.1:%d <host>`).\n\n", port, port, port)
	b.WriteString(shellVerbLines(aii, "dashboard-token", dir,
		"Or print the permanent access token to paste into the Access code box", false))
	return b.String()
}

func shellVerbLines(aii, verb, dir, lead string, nameFirstShell bool) string {
	var b strings.Builder
	said := false
	for _, sh := range tokenShells() {
		line, ok := sh.Command(aii, verb, "-dir", dir)
		if !ok {
			continue
		}
		if !said {
			if nameFirstShell {
				fmt.Fprintf(&b, "%s in %s:\n  %s\n", lead, sh.Name(), line)
			} else {
				fmt.Fprintf(&b, "%s:\n  %s\n", lead, line)
			}
		} else {
			fmt.Fprintf(&b, "or in %s:\n  %s\n", sh.Name(), line)
		}
		said = true
	}
	return b.String()
}

func tokenShells() []install.Shell {
	if runtime.GOOS == "windows" {
		return []install.Shell{install.PowerShell, install.Cmd}
	}
	return []install.Shell{install.POSIX}
}

func runSlots(_ []string, stdout, stderr io.Writer) int {
	root, err := install.Root()
	if err != nil {
		fmt.Fprintln(stderr, "slots:", err)
		return 1
	}
	ns, err := install.Slots(root)
	if err != nil {
		fmt.Fprintln(stderr, "slots:", err)
		return 1
	}
	if len(ns) == 0 {
		fmt.Fprintf(stdout, "No identity slots under %s — create one with: aii init\n", root)
		return 0
	}

	births := install.Births(root, ns, slotBorn)
	for _, n := range ns {
		slot := install.SlotName(n)

		b, read := births[slot]
		if !read {
			b = install.Birth{State: install.CouldNotTell, Why: "it was not read"}
		}
		label := b.Name
		if label == "" {
			label = "(" + b.Says() + ")"
		}
		port := install.ConfiguredPort(filepath.Join(root, slot), n)
		fmt.Fprintf(stdout, "  %-12s port %d  %s\n", slot, port, label)
	}
	return 0
}

var registerSlot = install.Register

func runRegister(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("register", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: aii register <slot>\n\nRegisters and starts the service for an existing slot.\n")
	}
	if code, done := parseVerbFlags(fs, args); done {
		return code
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return 2
	}
	slot := fs.Arg(0)

	root, err := install.Root()
	if err != nil {
		fmt.Fprintln(stderr, "register:", err)
		return 1
	}
	dir := filepath.Join(root, slot)
	if _, err := os.Stat(dir); err != nil {
		fmt.Fprintf(stderr, "register: %s does not exist — create it with: aii init\n", dir)
		return 1
	}

	started, notes, err := registerSlot(slot)
	for _, note := range notes {
		fmt.Fprintln(stderr, "note:", note)
	}
	if err != nil {
		fmt.Fprintln(stderr, "register:", err)
		return 1
	}
	if !started {
		fmt.Fprintf(stderr, "\nNot started. Try:\n  %s\n", install.StartCommand(slot, dir))
		return 1
	}

	registerMachineService(stderr)
	recordWithMachine(slot, dir, stderr)
	n, _ := strconv.Atoi(strings.TrimPrefix(slot, "identity-"))
	if code := awaitServing("register", slot, dir, install.ConfiguredPort(dir, n), stderr); code != 0 {
		return code
	}
	fmt.Fprintf(stdout, "Started %s%s\n", install.Unit, slot)
	return 0
}

func runStop(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("stop", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: aii stop [-wait duration] <slot>\n\nAsks a running identity to shut down and waits to see it gone. It stays registered.\n")
		fs.PrintDefaults()
	}
	wait := fs.Duration("wait", install.StopWait, "how long to wait for the identity to be gone before saying it is still running")
	if code, done := parseVerbFlags(fs, args); done {
		return code
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return 2
	}
	slot := fs.Arg(0)

	if *wait <= 0 {
		fmt.Fprintf(stderr, "stop: -wait must be more than zero (%s was given)\n", *wait)
		return 2
	}

	root, err := install.Root()
	if err != nil {
		fmt.Fprintln(stderr, "stop:", err)
		return 1
	}
	if _, err := os.Stat(filepath.Join(root, slot)); err != nil {
		fmt.Fprintf(stderr, "stop: inspect %s: %v\n", filepath.Join(root, slot), err)
		return 1
	}
	install.StopWait = *wait

	var seen *install.StopError
	switch err := install.Stop(slot); {
	case err == nil:
		fmt.Fprintf(stdout, "Stopped %s%s\n", install.Unit, slot)
		return 0
	case errors.As(err, &seen) && !seen.Asked:
		fmt.Fprintf(stderr, "Whether %s%s was asked to stop is not known: %s.\n", install.Unit, slot, seen.Seen)
		return 1
	case errors.As(err, &seen) && errors.Is(err, install.ErrStillRunning):
		fmt.Fprintf(stderr, "Asked %s%s to stop; it was still running: %s.\n", install.Unit, slot, seen.Seen)
		return 1
	case errors.As(err, &seen):
		fmt.Fprintf(stderr, "Asked %s%s to stop, but whether it stopped is not known: %s.\n", install.Unit, slot, seen.Seen)
		return 1
	case isNotRunning(err):

		fmt.Fprintf(stdout, "%s%s is not running\n", install.Unit, slot)
		return 0
	default:
		fmt.Fprintln(stderr, "stop:", err)
		return 1
	}
}

func runUnregister(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("unregister", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: aii unregister <slot>\n\nStops the identity and removes it from startup. The slot's data is left alone.\n")
	}
	if code, done := parseVerbFlags(fs, args); done {
		return code
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return 2
	}
	slot := fs.Arg(0)

	root, err := install.Root()
	if err != nil {
		fmt.Fprintln(stderr, "unregister:", err)
		return 1
	}
	dir := filepath.Join(root, slot)
	if _, err := os.Stat(dir); err != nil {
		fmt.Fprintf(stderr, "unregister: %s does not exist\n", dir)
		return 1
	}
	if err := install.Unregister(slot); err != nil {
		fmt.Fprintln(stderr, "unregister:", err)
		return 1
	}
	fmt.Fprintf(stdout, "Unregistered %s%s — its data is still at %s\n", install.Unit, slot, dir)

	forgetWithMachine(slot, dir, stderr)
	retireMachineIfLast(stdout, stderr)
	return 0
}

func parseVerbFlags(fs *flag.FlagSet, args []string) (code int, done bool) {
	err := fs.Parse(args)
	switch {
	case err == nil:
		return 0, false
	case errors.Is(err, flag.ErrHelp):
		return 0, true
	default:
		return 2, true
	}
}

const shellOffWords = "The identity runs without its shell until this is fixed. Once it is, the shell works, and init does not need to run again."
