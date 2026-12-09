//go:build acceptance

// Command acceptance is the pilot's runner. Its three verbs are separate:
//
//	check-manifest reads a version 2 case set and reports its hash and counts.
//	       It does not open a slot or execute setup.
//	drive  sends each case of a frozen manifest's set to a DISPOSABLE
//	       identity through its dashboard socket, waits for the identity
//	       to come to rest, and writes one observation line per attempt.
//	       It judges nothing.
//	score  joins the manifest, a human judge's verdicts and the driver's
//	       observations through internal/acceptance, which refuses an
//	       incomplete run.
//
// The build tag keeps it out of the default suite, so a green host gate
// says nothing about a live run: that is its own recorded invocation,
//
//	AII_ACCEPTANCE_DISPOSABLE=1 AII_ROOT=… AII_SLOT=… \
//	  go run -tags acceptance./test/acceptance drive -manifest m.json -set development -candidate COMMIT -binary PATH -out obs.jsonl
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/acceptance"
)

// Exit statuses.
const (
	exitPass    = 0 // drive: every case observed; score: the run passes
	exitFail    = 1 // drive: the run stopped; score: the run does not pass
	exitRefused = 2 // a refusal, an incomplete run, or a usage error
)

// restPoll is how often an attempt looks for rest, and restSettle how
// many consecutive looks must find it: one quiet look can fall in the
// gap between a turn ending and the work it queued being claimed.
const (
	restPoll   = time.Second
	restSettle = 2
	// probeWait bounds one answer from the dashboard, apart from the
	// attempt's own bound: a socket that stops answering is a failed
	// observer, not a busy identity.
	probeWait = 30 * time.Second
)

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

func run(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: acceptance check-manifest|drive|score [flags]")
		return exitRefused
	}
	switch args[0] {
	case "check-manifest":
		return readManifest(args[1:], stdout, stderr)
	case "drive":
		return runDrive(args[1:], getenv, stderr)
	case "score":
		return runScore(args[1:], stdout, stderr)
	}
	fmt.Fprintf(stderr, "acceptance: unknown verb %q (check-manifest, drive or score)\n", args[0])
	return exitRefused
}

func peekManifestVersion(path string) (int, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	var head struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return 0, false
	}
	return head.Version, true
}

func runDrive(args []string, getenv func(string) string, stderr io.Writer) int {
	fs := flag.NewFlagSet("drive", flag.ContinueOnError)
	fs.SetOutput(stderr)
	manifest := fs.String("manifest", "", "the frozen manifest")
	set := fs.String("set", "", "development or heldout")
	commit := fs.String("candidate", "", "full source commit from the candidate build record")
	binary := fs.String("binary", "", "candidate executable to fingerprint")
	binarySHA := fs.String("binary-sha256", "", "optional expected SHA-256 of the candidate executable")
	seal := fs.String("seal", "", "SHA-256 from the independent held-out freeze (heldout only)")
	seed := fs.String("seed", "", "frozen disposable seed tar archive (v2 owned runs only)")
	seedSHA := fs.String("seed-sha256", "", "expected SHA-256 of the frozen seed archive (v2 owned runs only)")
	relayControl := fs.String("provider-relay-control", "", "loopback provider relay control base URL (for fail_say)")
	arriveEndpoint := fs.String("arrive-endpoint", "", "loopback fixture channel adapter base URL (for arrive)")
	out := fs.String("out", "", "the observations file to create (never overwritten)")
	if err := fs.Parse(args); err != nil {
		return exitRefused
	}
	if *manifest == "" || *set == "" || *out == "" {
		fmt.Fprintln(stderr, "drive: -manifest, -set and -out are required")
		return exitRefused
	}
	// Refuse undeclared or unguarded hosts before reading any manifest.
	if getenv("AII_ACCEPTANCE_DISPOSABLE") != "1" {
		fmt.Fprintln(stderr, &refusal{needDisposable, "the operator has not declared this slot disposable; the driver sends it operator messages and its jobs may act"})
		return exitRefused
	}
	if live := getenv(liveIdentitiesEnv); live == "" || !filepath.IsAbs(live) {
		fmt.Fprintln(stderr, &refusal{needLiveNamed, fmt.Sprintf("%s is %q; the driver will not guess which identities are live", liveIdentitiesEnv, live)})
		return exitRefused
	}
	hasSeedFlag := *seed != "" || *seedSHA != ""
	ver, hasVer := peekManifestVersion(*manifest)
	if hasSeedFlag || (hasVer && ver == 2) {
		return runDriveOwned(ownedDriveArgs{
			manifest:       *manifest,
			set:            *set,
			commit:         *commit,
			binary:         *binary,
			binarySHA:      *binarySHA,
			seal:           *seal,
			seed:           *seed,
			seedSHA:        *seedSHA,
			relayControl:   *relayControl,
			arriveEndpoint: *arriveEndpoint,
			out:            *out,
		}, getenv, stderr)
	}
	// The slot is refused before anything else is read.
	t, err := resolveTarget(getenv, getenv(liveIdentitiesEnv))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitRefused
	}
	m, err := acceptance.LoadManifest(*manifest)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitRefused
	}
	cases, err := m.Cases(*set)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitRefused
	}
	binding, err := captureBinding(m, *set, *commit, *binary, *seal)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitRefused
	}
	// Evidence is never overwritten: a second run is a second file.
	f, err := os.OpenFile(*out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitRefused
	}
	defer f.Close()
	d := &driver{binding: binding, target: t, timeout: time.Duration(m.AttemptTimeoutSeconds) * time.Second, poll: restPoll, log: stderr}
	fmt.Fprintf(stderr, "acceptance: manifest %s, set %s, %d case(s), slot %s\n", m.SHA256, *set, len(cases), t.slotDir)
	if err := d.drive(context.Background(), cases, f); err != nil {
		fmt.Fprintf(stderr, "acceptance: the run stopped: %v — the observations written so far are kept, and a report over them is refused as incomplete\n", err)
		return exitFail
	}
	return exitPass
}

type ownedDriveArgs struct {
	manifest, set, commit, binary, binarySHA, seal, seed, seedSHA, relayControl, arriveEndpoint, out string
}

func parseSHA256Hex(raw string) ([sha256.Size]byte, error) {
	var out [sha256.Size]byte
	if len(raw) != 2*sha256.Size || raw != strings.ToLower(raw) {
		return out, fmt.Errorf("expected 64 lowercase hex digits")
	}
	b, err := hex.DecodeString(raw)
	if err != nil || len(b) != sha256.Size {
		return out, fmt.Errorf("invalid hex SHA-256")
	}
	copy(out[:], b)
	return out, nil
}

func runDriveOwned(a ownedDriveArgs, getenv func(string) string, stderr io.Writer) int {
	if err := checkOwnedEnv(getenv); err != nil {
		fmt.Fprintln(stderr, err)
		return exitRefused
	}
	if a.seed == "" || a.seedSHA == "" {
		fmt.Fprintln(stderr, "drive: owned v2 runs require both -seed and -seed-sha256")
		return exitRefused
	}
	seedDigest, err := parseSHA256Hex(a.seedSHA)
	if err != nil {
		fmt.Fprintf(stderr, "drive: -seed-sha256: %v\n", err)
		return exitRefused
	}
	m, err := acceptance.LoadOwnedManifest(a.manifest)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitRefused
	}
	if m.Set != a.set {
		fmt.Fprintf(stderr, "drive: owned manifest is for %s, requested %s\n", m.Set, a.set)
		return exitRefused
	}
	relayURL, err := validateLoopbackURL(a.relayControl, "-provider-relay-control")
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitRefused
	}
	arriveURL, err := validateLoopbackURL(a.arriveEndpoint, "-arrive-endpoint")
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitRefused
	}
	binding, err := captureOwnedBinding(m, a.set, a.commit, a.binary, a.binarySHA, a.seedSHA, a.seal)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitRefused
	}
	f, err := os.OpenFile(a.out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitRefused
	}
	defer f.Close()
	cases := m.Cases()
	d := &ownedDriver{
		binding:        binding,
		getenv:         getenv,
		binary:         a.binary,
		seedPath:       a.seed,
		seedDigest:     seedDigest,
		relayControl:   relayURL,
		arriveEndpoint: arriveURL,
		timeout:        time.Duration(m.AttemptTimeoutSeconds) * time.Second,
		poll:           restPoll,
		log:            stderr,
	}
	fmt.Fprintf(stderr, "acceptance: owned v2 manifest %s, set %s, %d case(s)\n", m.SHA256, a.set, len(cases))
	if err := d.drive(context.Background(), cases, f); err != nil {
		fmt.Fprintf(stderr, "acceptance: the owned run stopped: %v — the observations written so far are kept, and a report over them is refused as incomplete\n", err)
		return exitFail
	}
	return exitPass
}

func runScore(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("score", flag.ContinueOnError)
	fs.SetOutput(stderr)
	manifest := fs.String("manifest", "", "the frozen manifest")
	set := fs.String("set", "", "development or heldout")
	verdicts := fs.String("verdicts", "", "the judge's verdicts (JSON Lines)")
	observations := fs.String("observations", "", "the driver's observations (JSON Lines)")
	if err := fs.Parse(args); err != nil {
		return exitRefused
	}
	ver, hasVer := peekManifestVersion(*manifest)
	var v1 *acceptance.Manifest
	var v2 *acceptance.OwnedManifest
	var err error
	if hasVer && ver == 2 {
		v2, err = acceptance.LoadOwnedManifest(*manifest)
	} else {
		v1, err = acceptance.LoadManifest(*manifest)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitRefused
	}
	vs, err := acceptance.LoadVerdicts(*verdicts)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitRefused
	}
	obs, err := acceptance.LoadObservations(*observations)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitRefused
	}
	var r *acceptance.Report
	if v2 != nil {
		r, err = acceptance.ScoreOwned(v2, *set, vs, obs)
	} else {
		r, err = acceptance.Score(v1, *set, vs, obs)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitRefused
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(r); err != nil {
		fmt.Fprintln(stderr, err)
		return exitRefused
	}
	if !r.Pass {
		return exitFail
	}
	return exitPass
}

// driver runs attempts one at a time against one slot.
type driver struct {
	binding acceptance.RunBinding
	target  target
	timeout time.Duration
	poll    time.Duration
	log     io.Writer
}

// drive attempts every case in order and writes each observation as it
// is made, synced, so a run that stops keeps what it saw.
func (d *driver) drive(ctx context.Context, cases []acceptance.Case, out *os.File) error {
	enc := json.NewEncoder(out)
	for _, c := range cases {
		o, err := d.attempt(ctx, c)
		if err != nil {
			return fmt.Errorf("case %s: %w", c.ID(), err)
		}
		if err := enc.Encode(o); err != nil {
			return err
		}
		if err := out.Sync(); err != nil {
			return err
		}
		fmt.Fprintf(d.log, "acceptance: %s delivery=%s quiescent=%v usage_complete=%v unattributed=%v\n",
			o.AttemptID, o.Delivery, o.Quiescent, o.UsageComplete, o.Unattributed)
	}
	return nil
}

// attempt sends one case and watches the identity until it comes to
// rest or the bound runs out. An error means the driver could not
// observe — a failed socket or database read — and ends the run; a
// timeout is an observation (quiescent false), never an error and never
// a success.
func (d *driver) attempt(ctx context.Context, c acceptance.Case) (acceptance.Observation, error) {
	obs, err := d.target.openObserver()
	if err != nil {
		return acceptance.Observation{}, err
	}
	defer obs.st.Close()
	s, err := connect(ctx, d.target)
	if err != nil {
		return acceptance.Observation{}, err
	}
	defer s.close()

	// Rest before the attempt, so its window holds its own work. When
	// the identity will not settle the attempt still runs, and its
	// window is declared unattributed.
	settled, err := d.awaitRest(ctx, obs, s, nil, time.Now().Add(d.timeout))
	if err != nil {
		return acceptance.Observation{}, err
	}
	before, err := obs.alarmIDs()
	if err != nil {
		return acceptance.Observation{}, err
	}

	start := time.Now()
	deadline := start.Add(d.timeout)
	o := acceptance.Observation{
		Run:            d.binding,
		AttemptID:      fmt.Sprintf("%s-%d", c.ID(), start.UnixMilli()),
		VariantID:      c.VariantID,
		NegativeCaseID: c.NegativeCaseID,
		StartMS:        start.UnixMilli(),
		Unattributed:   !settled,
	}
	cctx, cancel := context.WithDeadline(ctx, deadline)
	o.Delivery, err = s.chat(cctx, o.AttemptID, c.Input)
	cancel()
	if err != nil {
		return acceptance.Observation{}, err
	}
	if time.Now().Before(deadline) {
		if o.Quiescent, err = d.awaitRest(ctx, obs, s, before, deadline); err != nil {
			return acceptance.Observation{}, err
		}
	}
	o.EndMS = time.Now().UnixMilli()

	if o.Usage, o.UsageGaps, err = obs.usage(o.StartMS, o.EndMS); err != nil {
		return acceptance.Observation{}, err
	}
	if !o.Quiescent {
		o.UsageGaps = append(o.UsageGaps, "the attempt did not come to rest within its bound — work after end_ms is outside the window")
	}
	o.UsageComplete = len(o.UsageGaps) == 0
	return o, nil
}

// awaitRest polls until the identity is at rest on restSettle
// consecutive looks — no turn running (the dashboard's probe), no open
// work session, nothing pending or claimed in the work queue, and no
// alarm armed since before (when given) — or until deadline. It reports
// false at the deadline and an error only when it could not look.
func (d *driver) awaitRest(ctx context.Context, obs observer, s *session, before map[string]bool, deadline time.Time) (bool, error) {
	quiet := 0
	for {
		pctx, cancel := context.WithTimeout(ctx, probeWait)
		active, err := s.turnActive(pctx)
		cancel()
		if err != nil {
			return false, fmt.Errorf("ask the dashboard whether a turn runs: %w", err)
		}
		busy := active
		if !busy {
			if busy, err = obs.busy(before); err != nil {
				return false, err
			}
		}
		if busy {
			quiet = 0
		} else {
			quiet++
			if quiet == restSettle {
				return true, nil
			}
		}
		if !time.Now().Before(deadline) {
			return false, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(min(d.poll, time.Until(deadline))):
		}
	}
}
