package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/secretscreen"
)

const ledgerScreenUsage = `usage: aii ledger screen FILE...

Reads each ledger file given (ledger.jsonl, or a closed segment
segment-*.jsonl.gz) and says, for each record, where the secret screen finds
text with the shape of a secret: an api key, a private key, a bearer token or
a card number. Each line names the record's seq, its type, the field and the
kind, never the value. A match in a field that is never rewritten (the model
stamp, the birth's Ring 0, a witness receipt) is said so.

It writes nothing and changes no record: signed records are never rewritten.
It does not verify the chain (aii ledger show does). A secret with no shape
is not found. A line that is not a record, or a last line cut short, is not
screened, and is said on standard error. Exit 0: every line screened and no
match; 1: a match, a line not screened, or a file that could not be read;
2: usage.

`

const (
	screenRemovable = "seq %d  %s  %s\n"
	screenKept      = "seq %d  %s  %s, a field that is never rewritten\n"
	screenNotRecord = "ledger screen: %s line %d is not a record; it is not screened\n"
	screenCutShort  = "ledger screen: %s line %d is cut short; it is not screened\n"
	screenUnread    = "ledger screen: %s cannot be read: %v\n"
	screenSummary   = "ledger screen: %d records read from %d files; %d matches. Nothing was changed.\n"
	screenNotWhole  = "ledger screen: %d lines were not screened, so this report is not whole.\n"

	screenUnknownType = "an unrecognised type"
)

func ledgerScreen(args []string, stdout, stderr io.Writer) int {
	fset := flag.NewFlagSet("ledger screen", flag.ContinueOnError)
	fset.SetOutput(stderr)
	fset.Usage = func() { fmt.Fprint(stderr, ledgerScreenUsage) }
	if err := fset.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fset.NArg() == 0 {
		fmt.Fprint(stderr, ledgerScreenUsage)
		return 2
	}
	out := bufio.NewWriter(stdout)
	defer out.Flush()
	records, matches, unscreened, failed := 0, 0, 0, false
	for _, path := range fset.Args() {
		n, m, u, err := screenLedgerFile(path, out, stderr)
		records += n
		matches += m
		unscreened += u
		if err != nil {
			fmt.Fprintf(stderr, screenUnread, path, err)
			failed = true
		}
	}
	if err := out.Flush(); err != nil {
		failed = true
	}
	fmt.Fprintf(stderr, screenSummary, records, fset.NArg(), matches)
	if unscreened > 0 {
		fmt.Fprintf(stderr, screenNotWhole, unscreened)
	}
	if failed || matches > 0 || unscreened > 0 {
		return 1
	}
	return 0
}

var knownTypes = func() map[ledger.EventType]bool {
	m := map[ledger.EventType]bool{}
	for _, t := range ledger.AllEventTypes() {
		m[t] = true
	}
	return m
}()

func screenLedgerFile(path string, out, stderr io.Writer) (int, int, int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, 0, err
	}
	defer f.Close()
	var r io.Reader = f
	if strings.HasSuffix(path, ".gz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			return 0, 0, 0, err
		}
		defer gz.Close()
		r = gz
	}
	br := bufio.NewReader(r)
	records, matches, unscreened := 0, 0, 0
	for line := 1; ; line++ {
		raw, err := br.ReadBytes('\n')
		if len(raw) > 0 && raw[len(raw)-1] == '\n' {
			raw = raw[:len(raw)-1]
		} else if len(raw) > 0 {

			fmt.Fprintf(stderr, screenCutShort, path, line)
			unscreened++
			raw = nil
		}
		if len(bytes.TrimSpace(raw)) > 0 {

			var rec ledger.Event
			if rec.UnmarshalJSON(raw) != nil || rec.Type == "" || len(rec.Payload) == 0 {
				fmt.Fprintf(stderr, screenNotRecord, path, line)
				unscreened++
			} else {
				records++
				removed, kept, ferr := secretscreen.Find(rec.Type, rec.Payload, secretscreen.HeldSet{})
				if ferr != nil {
					fmt.Fprintf(stderr, screenNotRecord, path, line)
					unscreened++
				}
				typ := string(rec.Type)
				if !knownTypes[rec.Type] {
					typ = screenUnknownType
				}
				for _, h := range removed {
					fmt.Fprintf(out, screenRemovable, rec.Seq, typ, h)
				}
				for _, h := range kept {
					fmt.Fprintf(out, screenKept, rec.Seq, typ, h)
				}
				matches += len(removed) + len(kept)
			}
		}
		if err == io.EOF {
			return records, matches, unscreened, nil
		}
		if err != nil {
			return records, matches, unscreened, err
		}
	}
}
