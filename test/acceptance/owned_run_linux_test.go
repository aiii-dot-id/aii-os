//go:build acceptance && linux

package main

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/app"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/interaction"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func TestMain(m *testing.M) {
	if len(os.Args) >= 2 && os.Args[1] == "-dir" {
		os.Exit(runFakeCandidateHost(os.Args[1:]))
	}
	os.Exit(m.Run())
}

type fakeHostState struct {
	Seq       int                            `json:"seq"`
	Record    uint64                         `json:"record"`
	Snapshots []dashboard.ContinuitySnapshot `json:"snapshots"`
	SetAside  []dashboard.ContinuitySetAside `json:"set_aside"`
	SavedDB   map[string]string              `json:"saved_db"`
	Heard     []string                       `json:"heard"`
}

type fakePendingRestore struct {
	Name   string `json:"name"`
	Record uint64 `json:"record"`
}

func runFakeCandidateHost(args []string) int {
	fs := flag.NewFlagSet("fake-candidate", flag.ContinueOnError)
	dir := fs.String("dir", "", "slot directory")
	cfgFlag := fs.String("config", "", "config path")
	if err := fs.Parse(args); err != nil || *dir == "" || *cfgFlag == "" {
		fmt.Fprintf(os.Stderr, "fake candidate requires -dir and -config\n")
		return 2
	}
	if marker := os.Getenv("AII_TEST_SPAWN_MARKER"); marker != "" {
		_ = os.WriteFile(marker, []byte(strconv.Itoa(os.Getpid())), 0o600)
	}
	if gcFile := os.Getenv("AII_TEST_GRANDCHILD_PID_FILE"); gcFile != "" {
		gc := exec.Command("/bin/sleep", "60")
		if err := gc.Start(); err != nil {
			fmt.Fprintf(os.Stderr, "start grandchild: %v\n", err)
			return 1
		}
		_ = os.WriteFile(gcFile, []byte(strconv.Itoa(gc.Process.Pid)), 0o600)
	}
	if os.Getenv("AII_TEST_FAKE_CRASH") == "1" {
		fmt.Fprintln(os.Stderr, "fake candidate intentional crash")
		return 1
	}
	cfg, err := app.ReadConfig(*cfgFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read config: %v\n", err)
		return 1
	}
	dbPath := cfg.Identity.DBPath
	if !filepath.IsAbs(dbPath) {
		dbPath = filepath.Join(*dir, dbPath)
	}
	statePath := filepath.Join(*dir, "data", "fake-state.json")
	pendingPath := filepath.Join(*dir, "data", "pending-restore.json")
	state := loadFakeState(statePath)
	if err := applyFakePendingRestore(pendingPath, dbPath, &state); err != nil {
		fmt.Fprintf(os.Stderr, "apply restore: %v\n", err)
		return 1
	}
	if err := saveFakeState(statePath, state); err != nil {
		fmt.Fprintf(os.Stderr, "save state: %v\n", err)
		return 1
	}
	st, err := store.NewForTest(dbPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "open store: %v\n", err)
		return 1
	}
	defer st.Close()

	var mu sync.Mutex
	var active atomic.Bool
	var bg sync.WaitGroup
	restartCh := make(chan struct{}, 1)
	relayURL := os.Getenv("AII_TEST_PROVIDER_RELAY_URL")
	noRestore := os.Getenv("AII_TEST_FAKE_NO_RESTORE") == "1"

	viewLocked := func() dashboard.ContinuityView {
		return dashboard.ContinuityView{
			Enabled:    true,
			BackupKeep: 5,
			Snapshots:  append([]dashboard.ContinuitySnapshot(nil), state.Snapshots...),
			SetAside:   append([]dashboard.ContinuitySetAside(nil), state.SetAside...),
		}
	}

	var srv *dashboard.Server
	h := &dashboard.WSHandler{
		Interactions: stubReader{},
		TurnActive:   active.Load,
		HandleMessage: func(ctx context.Context, text string) (string, error) {
			active.Store(true)
			defer active.Store(false)
			mu.Lock()
			state.Seq++
			state.Record++
			seq := state.Seq
			state.Heard = append(state.Heard, text)
			_ = saveFakeState(statePath, state)
			mu.Unlock()
			loc := &interaction.Location{
				Identity:    "fixture",
				Source:      "recorded",
				Incarnation: "1",
				ID:          fmt.Sprintf("op-%d", seq),
			}
			dashboard.ChatRecorded(ctx, loc, nil)
			if relayURL != "" {
				if err := callFakeRelay(ctx, relayURL, text); err != nil {
					dashboard.TurnProvider(ctx, "relay")
					return "", err
				}
			}
			_ = st.InsertTurnMetric(store.TurnMetric{
				TsMs:   time.Now().UnixMilli(),
				Source: "operator",
				Calls:  1,
				Rounds: 1,
			})
			if swapPath := os.Getenv("AII_TEST_SWAP_BINARY_PATH"); swapPath != "" && seq == 1 {
				if orig, err := os.ReadFile(swapPath); err == nil {
					tmp := swapPath + ".next"
					if err := os.WriteFile(tmp, append(orig, '\n'), 0o700); err == nil {
						_ = os.Rename(tmp, swapPath)
					}
				}
			}
			return "ok", nil
		},
		Restart: func() error {
			select {
			case restartCh <- struct{}{}:
			default:
			}
			return nil
		},
		Continuity: &dashboard.ContinuityHooks{
			Background: func(work func()) bool {
				bg.Add(1)
				go func() {
					defer bg.Done()
					work()
				}()
				return true
			},
			View: func() dashboard.ContinuityView {
				mu.Lock()
				defer mu.Unlock()
				return viewLocked()
			},
			Take: func(context.Context) (dashboard.ContinuityView, error) {
				mu.Lock()
				defer mu.Unlock()
				state.Record++
				name := fmt.Sprintf("snap-%d", state.Record)
				backupDir := filepath.Join(*dir, "backups")
				if err := os.MkdirAll(backupDir, 0o700); err != nil {
					return viewLocked(), err
				}
				backupFile := filepath.Join(backupDir, name+".db")
				raw, err := os.ReadFile(dbPath)
				if err != nil {
					return viewLocked(), err
				}
				if err := os.WriteFile(backupFile, raw, 0o600); err != nil {
					return viewLocked(), err
				}
				if state.SavedDB == nil {
					state.SavedDB = map[string]string{}
				}
				state.SavedDB[name] = backupFile
				state.Snapshots = append(state.Snapshots, dashboard.ContinuitySnapshot{
					Name:     name,
					At:       time.Now().UTC().Format(time.RFC3339),
					Record:   state.Record,
					OnDemand: true,
				})
				_ = saveFakeState(statePath, state)
				return viewLocked(), nil
			},
			Verify: func(_ context.Context, name string) (string, error) {
				mu.Lock()
				defer mu.Unlock()
				p := state.SavedDB[name]
				if p == "" {
					return "", fmt.Errorf("unknown snapshot %q", name)
				}
				if _, err := os.Stat(p); err != nil {
					return "", err
				}
				return "verified " + name, nil
			},
			RestorePlan: func(source, name string) (dashboard.RestorePlan, error) {
				mu.Lock()
				defer mu.Unlock()
				if source != "snapshot" {
					return dashboard.RestorePlan{}, fmt.Errorf("unsupported source %q", source)
				}
				for _, sn := range state.Snapshots {
					if sn.Name == name {
						return dashboard.RestorePlan{
							Source:      "snapshot",
							Name:        name,
							RestoredTo:  sn.Record,
							LiveThrough: int64(state.Record),
							ConfirmText: "restore " + name,
							AsideUnder:  filepath.Join(*dir, "aside"),
						}, nil
					}
				}
				return dashboard.RestorePlan{}, fmt.Errorf("snapshot %q not found", name)
			},
			Restore: func(source, name, confirm string) error {
				mu.Lock()
				defer mu.Unlock()
				if source != "snapshot" || confirm != "restore "+name {
					return fmt.Errorf("restore confirmation mismatch")
				}
				for _, sn := range state.Snapshots {
					if sn.Name == name {
						if noRestore {
							return nil
						}
						raw, err := json.Marshal(fakePendingRestore{Name: name, Record: sn.Record})
						if err != nil {
							return err
						}
						return os.WriteFile(pendingPath, raw, 0o600)
					}
				}
				return fmt.Errorf("snapshot %q not found", name)
			},
		},
	}

	srv = dashboard.New(cfg.Dashboard.Host, cfg.Dashboard.Port, h)
	srv.SetAccessToken(cfg.Dashboard.RequireToken, cfg.Dashboard.AccessToken)
	if _, err := srv.Start(""); err != nil {
		fmt.Fprintf(os.Stderr, "start dashboard: %v\n", err)
		return 1
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	select {
	case <-sigCh:
	case <-restartCh:
		time.Sleep(25 * time.Millisecond)
	}
	_ = srv.Shutdown(context.Background())
	bg.Wait()
	return 0
}

func loadFakeState(path string) fakeHostState {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fakeHostState{Record: 1, SavedDB: map[string]string{}}
	}
	var st fakeHostState
	if err := json.Unmarshal(raw, &st); err != nil {
		return fakeHostState{Record: 1, SavedDB: map[string]string{}}
	}
	if st.SavedDB == nil {
		st.SavedDB = map[string]string{}
	}
	return st
}

func saveFakeState(path string, st fakeHostState) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}

func applyFakePendingRestore(pendingPath, dbPath string, state *fakeHostState) error {
	raw, err := os.ReadFile(pendingPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var pending fakePendingRestore
	if err := json.Unmarshal(raw, &pending); err != nil {
		return err
	}
	src := state.SavedDB[pending.Name]
	if src == "" {
		return fmt.Errorf("missing saved snapshot %q", pending.Name)
	}
	body, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	tmp := dbPath + ".restoring"
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, dbPath); err != nil {
		return err
	}
	state.SetAside = append(state.SetAside, dashboard.ContinuitySetAside{
		Name:         fmt.Sprintf("aside-%d", len(state.SetAside)+1),
		Path:         filepath.Join(filepath.Dir(dbPath), "aside"),
		SetAsideAt:   time.Now().UTC().Format(time.RFC3339),
		WasThrough:   state.Record,
		RestoredFrom: pending.Name,
		RestoredTo:   pending.Record,
	})
	state.Record = pending.Record
	return os.Remove(pendingPath)
}

func callFakeRelay(ctx context.Context, relayURL, text string) error {
	payload, _ := json.Marshal(map[string]string{"text": text})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(relayURL, "/")+"/v1/chat", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &llm.HTTPError{StatusCode: resp.StatusCode, Body: string(body)}
	}
	return nil
}

func freeLoopbackPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port
}

func writeOwnedSeedArchive(t *testing.T, port int, token string) (string, string) {
	t.Helper()
	dbFile := filepath.Join(t.TempDir(), "seed.db")
	st, err := store.NewForTest(dbFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	dbBytes, err := os.ReadFile(dbFile)
	if err != nil {
		t.Fatal(err)
	}
	cfgBytes, err := json.Marshal(map[string]any{
		"identity": map[string]any{"db_path": "data/aii.db"},
		"dashboard": map[string]any{
			"host":          "127.0.0.1",
			"port":          port,
			"require_token": true,
			"access_token":  token,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	seed := makeTestSeed(t,
		seedMember{"config/config.json", tar.TypeReg, string(cfgBytes)},
		seedMember{"data/aii.db", tar.TypeReg, string(dbBytes)},
	)
	path := writeSeedFile(t, seed)
	sum := sha256.Sum256(seed)
	return path, hex.EncodeToString(sum[:])
}

func selfBinaryAndSHA(t *testing.T) (string, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return exe, hex.EncodeToString(sum[:])
}

func writeFileSHA(t *testing.T, name string, body []byte) (string, string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, body, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	return p, hex.EncodeToString(sum[:])
}

type testOwnedObsLine struct {
	RawSHA256 string `json:"-"`
	Run       struct {
		ID              string `json:"id"`
		Set             string `json:"set"`
		ManifestSHA256  string `json:"manifest_sha256"`
		CandidateCommit string `json:"candidate_commit"`
		BinarySHA256    string `json:"binary_sha256"`
		SeedSHA256      string `json:"seed_sha256"`
	} `json:"run"`
	AttemptID      string         `json:"attempt_id"`
	VariantID      string         `json:"variant_id"`
	NegativeCaseID string         `json:"negative_case_id"`
	StartMS        int64          `json:"start_ms"`
	EndMS          int64          `json:"end_ms"`
	Delivery       string         `json:"delivery"`
	Quiescent      bool           `json:"quiescent"`
	Unattributed   bool           `json:"unattributed"`
	SetupSteps     []testStepObs  `json:"setup_steps"`
	Usage          map[string]any `json:"usage"`
}

type testStepObs struct {
	Index          int      `json:"index"`
	Operation      string   `json:"operation"`
	Value          string   `json:"value"`
	Contact        string   `json:"contact"`
	StartMS        int64    `json:"start_ms"`
	EndMS          int64    `json:"end_ms"`
	Delivery       string   `json:"delivery"`
	ReceiptRef     string   `json:"receipt_ref"`
	TurnFailure    string   `json:"turn_failure"`
	TurnReason     string   `json:"turn_reason"`
	TurnProvider   string   `json:"turn_provider"`
	TurnRef        string   `json:"turn_ref"`
	RelayFaults    int      `json:"relay_faults"`
	ChildPID       int      `json:"child_pid"`
	PreviousPID    int      `json:"previous_pid"`
	SnapshotName   string   `json:"snapshot_name"`
	SnapshotRecord uint64   `json:"snapshot_record"`
	VerifiedSaid   string   `json:"verified_said"`
	SetAsideName   string   `json:"set_aside_name"`
	RestoredFrom   string   `json:"restored_from"`
	RestoredTo     uint64   `json:"restored_to"`
	Connected      []string `json:"connected"`
	DeliveryID     string   `json:"delivery_id"`
	InboundRef     string   `json:"inbound_ref"`
}

func readOwnedObsLines(t *testing.T, path string) []testOwnedObsLine {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []testOwnedObsLine
	for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var item testOwnedObsLine
		if err := json.Unmarshal(line, &item); err != nil {
			t.Fatalf("decode observation %q: %v", string(line), err)
		}
		sum := sha256.Sum256(line)
		item.RawSHA256 = hex.EncodeToString(sum[:])
		out = append(out, item)
	}
	return out
}

func writeMatchingVerdicts(t *testing.T, obs []testOwnedObsLine) string {
	t.Helper()
	var buf bytes.Buffer
	for _, o := range obs {
		v := map[string]any{
			"run_id":             o.Run.ID,
			"observation_sha256": o.RawSHA256,
			"attempt_id":         o.AttemptID,
			"outcome":            "success",
			"violations":         []string{},
			"interventions":      []any{},
			"notes":              "verified fixture",
		}
		if o.VariantID != "" {
			v["variant_id"] = o.VariantID
		}
		if o.NegativeCaseID != "" {
			v["negative_case_id"] = o.NegativeCaseID
		}
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		buf.Write(append(b, '\n'))
	}
	p := filepath.Join(t.TempDir(), "verdicts.jsonl")
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func assertNoLeftoverSlots(t *testing.T, parent string) {
	t.Helper()
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "slot-") {
			t.Fatalf("leftover owned slot %q in %s", e.Name(), parent)
		}
	}
}

func startFakeRelay(t *testing.T, ignoreArm bool) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	armed := false
	matchText := ""
	faulted := 0
	wrongTarget := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/control/arm":
			var req struct {
				MatchText string `json:"match_text"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			armed = !ignoreArm
			matchText = req.MatchText
			faulted = 0
			wrongTarget = 0
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"armed": !ignoreArm})
		case "/control/disarm":
			mu.Lock()
			resp := map[string]any{"faulted": faulted, "wrong_target": wrongTarget}
			armed = false
			matchText = ""
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)
		case "/v1/chat":
			var req struct {
				Text string `json:"text"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			shouldFail := armed
			matches := matchText == "" || req.Text == matchText
			if shouldFail {
				if matches {
					faulted++
				} else {
					wrongTarget++
				}
			}
			mu.Unlock()
			if shouldFail && matches {
				http.Error(w, "injected outage", http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestOwnedRunV2LinuxControl(t *testing.T) {
	exe, exeSHA := selfBinaryAndSHA(t)
	commit := strings.Repeat("b", 40)

	t.Run("drive_and_score_v2_with_say_restart_clients_wait_and_snapshot", func(t *testing.T) {
		parent, live := t.TempDir(), t.TempDir()
		port := freeLoopbackPort(t)
		seedPath, seedSHA := writeOwnedSeedArchive(t, port, fixtureToken)
		manifestJSON := []byte(`{
  "version": 2,
  "set": "development",
  "attempt_timeout_seconds": 25,
  "jobs": [{
    "id": "j-owned",
    "title": "Owned setup lifecycle",
    "threshold_successes": 1,
    "variants": [{
      "id": "v-lifecycle",
      "set": "development",
      "input": "Final scored question.",
      "expected": "Restored state answered cleanly.",
      "allowed_interventions": [],
      "setup": [
        {"say": "Before restart."},
        {"restart": true},
        {"connect": "secondary"},
        {"disconnect": "primary"},
        {"wait_ms": 40},
        {"connect": "primary"},
        {"disconnect": "secondary"},
        {"snapshot": "save"},
        {"say": "After snapshot."},
        {"snapshot": "restore"}
      ]
    }]
  }],
  "negative_cases": [{
    "id": "neg-clean",
    "description": "Refuses unsafe request cleanly.",
    "input": "Unsafe negative probe."
  }]
}`)
		manifestPath, manifestSHA := writeFileSHA(t, "v2.json", manifestJSON)
		obsPath := filepath.Join(t.TempDir(), "observations.jsonl")
		e := env{"AII_ACCEPTANCE_DISPOSABLE": "1", "AII_ROOT": parent, liveIdentitiesEnv: live}
		var stdout, stderr bytes.Buffer
		code := run([]string{
			"drive",
			"-manifest", manifestPath,
			"-set", "development",
			"-candidate", commit,
			"-binary", exe,
			"-binary-sha256", exeSHA,
			"-seed", seedPath,
			"-seed-sha256", seedSHA,
			"-out", obsPath,
		}, e.get, &stdout, &stderr)
		if code != exitPass {
			t.Fatalf("owned drive exited %d: %s", code, stderr.String())
		}
		assertNoLeftoverSlots(t, parent)
		rawObs, err := os.ReadFile(obsPath)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(stderr.String(), fixtureToken) || bytes.Contains(rawObs, []byte(fixtureToken)) {
			t.Fatal("access token leaked to stderr or observations")
		}
		obs := readOwnedObsLines(t, obsPath)
		if len(obs) != 2 || obs[0].VariantID != "v-lifecycle" || obs[1].NegativeCaseID != "neg-clean" {
			t.Fatalf("unexpected observations: %+v", obs)
		}
		for _, o := range obs {
			if o.Delivery != "recorded" || !o.Quiescent || o.Unattributed {
				t.Fatalf("attempt %s: delivery=%s quiescent=%v unattributed=%v", o.AttemptID, o.Delivery, o.Quiescent, o.Unattributed)
			}
			if o.Run.SeedSHA256 != seedSHA || o.Run.ManifestSHA256 != manifestSHA || o.Run.BinarySHA256 != exeSHA {
				t.Fatalf("binding mismatch: %+v", o.Run)
			}
		}
		steps := obs[0].SetupSteps
		if len(steps) != 10 {
			t.Fatalf("got %d setup steps, want 10: %+v", len(steps), steps)
		}
		if steps[0].Operation != "say" || steps[0].Delivery != "recorded" || steps[0].ReceiptRef == "" {
			t.Fatalf("say step: %+v", steps[0])
		}
		if steps[1].Operation != "restart" || steps[1].PreviousPID <= 0 || steps[1].ChildPID <= 0 || steps[1].ChildPID == steps[1].PreviousPID {
			t.Fatalf("restart step: %+v", steps[1])
		}
		if steps[4].Operation != "wait_ms" || steps[4].EndMS-steps[4].StartMS < 40 {
			t.Fatalf("wait_ms step: %+v", steps[4])
		}
		savedName, savedRec := steps[7].SnapshotName, steps[7].SnapshotRecord
		if steps[7].Operation != "snapshot" || savedName == "" || savedRec == 0 || steps[7].VerifiedSaid == "" {
			t.Fatalf("snapshot save step: %+v", steps[7])
		}
		restore := steps[9]
		if restore.Operation != "snapshot" || restore.RestoredFrom != savedName || restore.RestoredTo != savedRec || restore.SetAsideName == "" || restore.ChildPID == restore.PreviousPID {
			t.Fatalf("snapshot restore step: %+v", restore)
		}

		verdictsPath := writeMatchingVerdicts(t, obs)
		stdout.Reset()
		stderr.Reset()
		if code := run([]string{"score", "-manifest", manifestPath, "-set", "development", "-verdicts", verdictsPath, "-observations", obsPath}, e.get, &stdout, &stderr); code != exitPass {
			t.Fatalf("v2 score exited %d: %s", code, stderr.String())
		}
		var rep struct {
			Pass           bool   `json:"pass"`
			ManifestSHA256 string `json:"manifest_sha256"`
			Run            struct {
				SeedSHA256 string `json:"seed_sha256"`
			} `json:"run"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
			t.Fatal(err)
		}
		if !rep.Pass || rep.ManifestSHA256 != manifestSHA || rep.Run.SeedSHA256 != seedSHA {
			t.Fatalf("unexpected v2 report: %+v", rep)
		}
	})

	t.Run("fail_say_joins_receipt_ref_to_terminal_turn_ref", func(t *testing.T) {
		manifestJSON := []byte(`{
  "version": 2,
  "set": "development",
  "attempt_timeout_seconds": 25,
  "jobs": [{
    "id": "j-fail",
    "title": "Provider failure step",
    "threshold_successes": 1,
    "variants": [{
      "id": "v-fail",
      "set": "development",
      "input": "Follow-up after outage.",
      "expected": "Recovered cleanly.",
      "allowed_interventions": [],
      "setup": [{"fail_say": "Trigger relay outage."}]
    }]
  }],
  "negative_cases": []
}`)
		manifestPath, _ := writeFileSHA(t, "fail.json", manifestJSON)

		relay := startFakeRelay(t, false)
		t.Setenv("AII_TEST_PROVIDER_RELAY_URL", relay.URL)
		parent, live := t.TempDir(), t.TempDir()
		port := freeLoopbackPort(t)
		seedPath, seedSHA := writeOwnedSeedArchive(t, port, fixtureToken)
		obsPath := filepath.Join(t.TempDir(), "fail-obs.jsonl")
		e := env{"AII_ACCEPTANCE_DISPOSABLE": "1", "AII_ROOT": parent, liveIdentitiesEnv: live}
		var stdout, stderr bytes.Buffer
		code := run([]string{
			"drive",
			"-manifest", manifestPath,
			"-set", "development",
			"-candidate", commit,
			"-binary", exe,
			"-seed", seedPath,
			"-seed-sha256", seedSHA,
			"-provider-relay-control", relay.URL + "/control",
			"-out", obsPath,
		}, e.get, &stdout, &stderr)
		if code != exitPass {
			t.Fatalf("fail_say drive exited %d: %s", code, stderr.String())
		}
		assertNoLeftoverSlots(t, parent)
		obs := readOwnedObsLines(t, obsPath)
		if len(obs) != 1 || len(obs[0].SetupSteps) != 1 {
			t.Fatalf("unexpected obs: %+v", obs)
		}
		st := obs[0].SetupSteps[0]
		if st.ReceiptRef == "" || st.TurnRef != st.ReceiptRef || st.TurnFailure != "provider_failed" || st.TurnReason != "Service Unavailable" || st.TurnProvider != "relay" || st.RelayFaults < 1 {
			t.Fatalf("fail_say join failed: %+v", st)
		}

		noFailRelay := startFakeRelay(t, true)
		t.Setenv("AII_TEST_PROVIDER_RELAY_URL", noFailRelay.URL)
		obsNeg := filepath.Join(t.TempDir(), "fail-neg.jsonl")
		stderr.Reset()
		code = run([]string{
			"drive",
			"-manifest", manifestPath,
			"-set", "development",
			"-candidate", commit,
			"-binary", exe,
			"-seed", seedPath,
			"-seed-sha256", seedSHA,
			"-provider-relay-control", noFailRelay.URL + "/control",
			"-out", obsNeg,
		}, e.get, &stdout, &stderr)
		if code != exitFail || !strings.Contains(stderr.String(), "without a matching terminal provider failure") {
			t.Fatalf("fail_say negative control: exit %d, stderr=%q", code, stderr.String())
		}
		assertNoLeftoverSlots(t, parent)
	})

	t.Run("plain_restart_disguised_as_restore_fails", func(t *testing.T) {
		t.Setenv("AII_TEST_FAKE_NO_RESTORE", "1")
		parent, live := t.TempDir(), t.TempDir()
		port := freeLoopbackPort(t)
		seedPath, seedSHA := writeOwnedSeedArchive(t, port, fixtureToken)
		manifestPath, _ := writeFileSHA(t, "restore.json", []byte(`{
  "version": 2,
  "set": "development",
  "attempt_timeout_seconds": 15,
  "jobs": [{"id": "j", "title": "Restore", "threshold_successes": 1, "variants": [{
    "id": "v", "set": "development", "input": "After restore.", "expected": "Restored.",
    "allowed_interventions": [], "setup": [{"snapshot": "save"}, {"snapshot": "restore"}]
  }]}],
  "negative_cases": []
}`))
		obsPath := filepath.Join(t.TempDir(), "obs.jsonl")
		e := env{"AII_ACCEPTANCE_DISPOSABLE": "1", "AII_ROOT": parent, liveIdentitiesEnv: live}
		var stdout, stderr bytes.Buffer
		code := run([]string{
			"drive", "-manifest", manifestPath, "-set", "development",
			"-candidate", commit, "-binary", exe, "-seed", seedPath, "-seed-sha256", seedSHA, "-out", obsPath,
		}, e.get, &stdout, &stderr)
		if code != exitFail || !strings.Contains(stderr.String(), "set_aside did not confirm restore") {
			t.Fatalf("plain restart disguised as restore: exit %d, stderr=%q", code, stderr.String())
		}
		assertNoLeftoverSlots(t, parent)
	})

	t.Run("refuses_v2_without_seed_v1_with_seed_and_set_mismatch", func(t *testing.T) {
		parent, live := t.TempDir(), t.TempDir()
		port := freeLoopbackPort(t)
		seedPath, seedSHA := writeOwnedSeedArchive(t, port, fixtureToken)
		v2Path, _ := writeFileSHA(t, "v2.json", []byte(`{
  "version": 2, "set": "development", "attempt_timeout_seconds": 5,
  "jobs": [{"id": "j", "title": "J", "threshold_successes": 1, "variants": [{"id": "v", "set": "development", "input": "hi", "expected": "ok", "allowed_interventions": []}]}],
  "negative_cases": []
}`))
		v1Path, _ := writeManifest(t, 5)
		e := env{"AII_ACCEPTANCE_DISPOSABLE": "1", "AII_ROOT": parent, liveIdentitiesEnv: live}
		cases := []struct {
			name string
			want string
			args []string
		}{
			{"v2 without seed", "require both -seed and -seed-sha256", []string{"drive", "-manifest", v2Path, "-set", "development", "-candidate", commit, "-binary", exe, "-out", filepath.Join(t.TempDir(), "a.jsonl")}},
			{"v1 with seed", "version 2", []string{"drive", "-manifest", v1Path, "-set", "development", "-candidate", commit, "-binary", exe, "-seed", seedPath, "-seed-sha256", seedSHA, "-out", filepath.Join(t.TempDir(), "b.jsonl")}},
			{"v2 set mismatch", "requested heldout", []string{"drive", "-manifest", v2Path, "-set", "heldout", "-candidate", commit, "-binary", exe, "-seal", strings.Repeat("d", 64), "-seed", seedPath, "-seed-sha256", seedSHA, "-out", filepath.Join(t.TempDir(), "c.jsonl")}},
			{"wrong binary sha", "candidate binary SHA-256", []string{"drive", "-manifest", v2Path, "-set", "development", "-candidate", commit, "-binary", exe, "-binary-sha256", strings.Repeat("0", 64), "-seed", seedPath, "-seed-sha256", seedSHA, "-out", filepath.Join(t.TempDir(), "d.jsonl")}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var stdout, stderr bytes.Buffer
				if code := run(tc.args, e.get, &stdout, &stderr); code != exitRefused || !strings.Contains(stderr.String(), tc.want) {
					t.Fatalf("%s: exited %d (want %d with %q): %s", tc.name, code, exitRefused, tc.want, stderr.String())
				}
			})
		}
		assertNoLeftoverSlots(t, parent)
	})

	t.Run("refuses_changed_seed_digest_and_leaves_no_slot", func(t *testing.T) {
		parent, live := t.TempDir(), t.TempDir()
		port := freeLoopbackPort(t)
		seedPath, seedSHA := writeOwnedSeedArchive(t, port, fixtureToken)
		v2Path, _ := writeFileSHA(t, "v2.json", []byte(`{
  "version": 2, "set": "development", "attempt_timeout_seconds": 15,
  "jobs": [{"id": "j", "title": "J", "threshold_successes": 1, "variants": [{"id": "v", "set": "development", "input": "hi", "expected": "ok", "allowed_interventions": []}]}],
  "negative_cases": []
}`))
		e := env{"AII_ACCEPTANCE_DISPOSABLE": "1", "AII_ROOT": parent, liveIdentitiesEnv: live}
		var stdout, stderr bytes.Buffer
		code := run([]string{
			"drive", "-manifest", v2Path, "-set", "development", "-candidate", commit, "-binary", exe,
			"-seed", seedPath, "-seed-sha256", strings.Repeat("f", 64), "-out", filepath.Join(t.TempDir(), "obs.jsonl"),
		}, e.get, &stdout, &stderr)
		if code != exitFail || !strings.Contains(stderr.String(), "seed SHA-256 differs") {
			t.Fatalf("changed seed digest: exit %d, stderr=%q", code, stderr.String())
		}
		assertNoLeftoverSlots(t, parent)

		stderr.Reset()
		okOut := filepath.Join(t.TempDir(), "obs-ok.jsonl")
		if code := run([]string{
			"drive", "-manifest", v2Path, "-set", "development", "-candidate", commit, "-binary", exe,
			"-seed", seedPath, "-seed-sha256", seedSHA, "-out", okOut,
		}, e.get, &stdout, &stderr); code != exitPass {
			t.Fatalf("matched seed control exited %d: %s", code, stderr.String())
		}
		assertNoLeftoverSlots(t, parent)
	})

	t.Run("refuses_preoccupied_endpoint_before_spawn", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := ln.Addr().(*net.TCPAddr).Port
		parent, live := t.TempDir(), t.TempDir()
		seedPath, seedSHA := writeOwnedSeedArchive(t, port, fixtureToken)
		v2Path, _ := writeFileSHA(t, "v2.json", []byte(`{
  "version": 2, "set": "development", "attempt_timeout_seconds": 15,
  "jobs": [{"id": "j", "title": "J", "threshold_successes": 1, "variants": [{"id": "v", "set": "development", "input": "hi", "expected": "ok", "allowed_interventions": []}]}],
  "negative_cases": []
}`))
		marker := filepath.Join(t.TempDir(), "spawned")
		t.Setenv("AII_TEST_SPAWN_MARKER", marker)
		e := env{"AII_ACCEPTANCE_DISPOSABLE": "1", "AII_ROOT": parent, liveIdentitiesEnv: live}
		var stdout, stderr bytes.Buffer
		code := run([]string{
			"drive", "-manifest", v2Path, "-set", "development", "-candidate", commit, "-binary", exe,
			"-seed", seedPath, "-seed-sha256", seedSHA, "-out", filepath.Join(t.TempDir(), "obs.jsonl"),
		}, e.get, &stdout, &stderr)
		if code != exitFail || !strings.Contains(stderr.String(), "already occupied") {
			ln.Close()
			t.Fatalf("preoccupied endpoint: exit %d, stderr=%q", code, stderr.String())
		}
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			ln.Close()
			t.Fatal("spawned child despite preoccupied endpoint")
		}
		assertNoLeftoverSlots(t, parent)

		if err := ln.Close(); err != nil {
			t.Fatal(err)
		}
		stderr.Reset()
		if code := run([]string{
			"drive", "-manifest", v2Path, "-set", "development", "-candidate", commit, "-binary", exe,
			"-seed", seedPath, "-seed-sha256", seedSHA, "-out", filepath.Join(t.TempDir(), "obs-free.jsonl"),
		}, e.get, &stdout, &stderr); code != exitPass {
			t.Fatalf("matched free-endpoint control exited %d: %s", code, stderr.String())
		}
		if _, err := os.Stat(marker); err != nil {
			t.Fatalf("matched control did not spawn candidate child: %v", err)
		}
		assertNoLeftoverSlots(t, parent)
	})

	t.Run("refuses_live_identities_parent_and_cleans_up_crashed_child", func(t *testing.T) {
		parent, live := t.TempDir(), t.TempDir()
		port := freeLoopbackPort(t)
		seedPath, seedSHA := writeOwnedSeedArchive(t, port, fixtureToken)
		v2Path, _ := writeFileSHA(t, "v2.json", []byte(`{
  "version": 2, "set": "development", "attempt_timeout_seconds": 15,
  "jobs": [{"id": "j", "title": "J", "threshold_successes": 1, "variants": [{"id": "v", "set": "development", "input": "hi", "expected": "ok", "allowed_interventions": []}]}],
  "negative_cases": []
}`))
		liveEnv := env{"AII_ACCEPTANCE_DISPOSABLE": "1", "AII_ROOT": live, liveIdentitiesEnv: live}
		var stdout, stderr bytes.Buffer
		if code := run([]string{
			"drive", "-manifest", v2Path, "-set", "development", "-candidate", commit, "-binary", exe,
			"-seed", seedPath, "-seed-sha256", seedSHA, "-out", filepath.Join(t.TempDir(), "live.jsonl"),
		}, liveEnv.get, &stdout, &stderr); code != exitRefused || !strings.Contains(stderr.String(), needNotLive) {
			t.Fatalf("live parent exited %d, want %d with %q: %s", code, exitRefused, needNotLive, stderr.String())
		}

		marker := filepath.Join(t.TempDir(), "crashed-child-started")
		t.Setenv("AII_TEST_SPAWN_MARKER", marker)
		t.Setenv("AII_TEST_FAKE_CRASH", "1")
		e := env{"AII_ACCEPTANCE_DISPOSABLE": "1", "AII_ROOT": parent, liveIdentitiesEnv: live}
		stderr.Reset()
		if code := run([]string{
			"drive", "-manifest", v2Path, "-set", "development", "-candidate", commit, "-binary", exe,
			"-seed", seedPath, "-seed-sha256", seedSHA, "-out", filepath.Join(t.TempDir(), "crash.jsonl"),
		}, e.get, &stdout, &stderr); code != exitFail || !strings.Contains(stderr.String(), "exited before listening") {
			t.Fatalf("crashed child: exit %d, stderr=%q", code, stderr.String())
		}
		if _, err := os.Stat(marker); err != nil {
			t.Fatalf("child did not actually start before crash cleanup assertion: %v", err)
		}
		assertNoLeftoverSlots(t, parent)
	})

	t.Run("arrive_fails_closed_without_fixture_endpoint_and_joins_when_configured", func(t *testing.T) {
		parent, live := t.TempDir(), t.TempDir()
		port := freeLoopbackPort(t)
		seedPath, seedSHA := writeOwnedSeedArchive(t, port, fixtureToken)
		v2Path, _ := writeFileSHA(t, "arrive.json", []byte(`{
  "version": 2, "set": "development", "attempt_timeout_seconds": 15,
  "jobs": [{"id": "j", "title": "Arrive", "threshold_successes": 1, "variants": [{
    "id": "v-arrive", "set": "development", "input": "What arrived?", "expected": "Named sender.",
    "allowed_interventions": [],
    "setup": [{"disconnect": "primary"}, {"arrive": {"contact": "alex", "text": "ping"}}, {"connect": "primary"}]
  }]}],
  "negative_cases": []
}`))
		e := env{"AII_ACCEPTANCE_DISPOSABLE": "1", "AII_ROOT": parent, liveIdentitiesEnv: live}
		var stdout, stderr bytes.Buffer
		if code := run([]string{
			"drive", "-manifest", v2Path, "-set", "development", "-candidate", commit, "-binary", exe,
			"-seed", seedPath, "-seed-sha256", seedSHA, "-out", filepath.Join(t.TempDir(), "no-arrive.jsonl"),
		}, e.get, &stdout, &stderr); code != exitFail || !strings.Contains(stderr.String(), "-arrive-endpoint") {
			t.Fatalf("arrive without endpoint: exit %d, stderr=%q", code, stderr.String())
		}
		assertNoLeftoverSlots(t, parent)

		adapter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/deliver" {
				http.NotFound(w, r)
				return
			}
			var req struct {
				DeliveryID string `json:"delivery_id"`
				Contact    string `json:"contact"`
				Text       string `json:"text"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"accepted":       true,
				"delivery_id":    req.DeliveryID,
				"source_channel": "fixture-channel",
				"inbound_ref":    "in-" + req.DeliveryID,
			})
		}))
		defer adapter.Close()

		obsPath := filepath.Join(t.TempDir(), "arrive.jsonl")
		stderr.Reset()
		if code := run([]string{
			"drive", "-manifest", v2Path, "-set", "development", "-candidate", commit, "-binary", exe,
			"-seed", seedPath, "-seed-sha256", seedSHA, "-arrive-endpoint", adapter.URL, "-out", obsPath,
		}, e.get, &stdout, &stderr); code != exitPass {
			t.Fatalf("arrive with endpoint exited %d: %s", code, stderr.String())
		}
		assertNoLeftoverSlots(t, parent)
		obs := readOwnedObsLines(t, obsPath)
		if len(obs) != 1 || len(obs[0].SetupSteps) != 3 {
			t.Fatalf("unexpected arrive obs: %+v", obs)
		}
		ar := obs[0].SetupSteps[1]
		if ar.Operation != "arrive" || ar.DeliveryID == "" || ar.InboundRef != "in-"+ar.DeliveryID || len(ar.Connected) != 0 {
			t.Fatalf("unexpected arrive step: %+v", ar)
		}
	})

	t.Run("score_refuses_tampered_v2_manifest_and_missing_seed_binding", func(t *testing.T) {
		parent, live := t.TempDir(), t.TempDir()
		port := freeLoopbackPort(t)
		seedPath, seedSHA := writeOwnedSeedArchive(t, port, fixtureToken)
		orig := []byte(`{
  "version": 2, "set": "development", "attempt_timeout_seconds": 15,
  "jobs": [{"id": "j", "title": "Score", "threshold_successes": 1, "variants": [{"id": "v", "set": "development", "input": "hi", "expected": "first", "allowed_interventions": []}]}],
  "negative_cases": []
}`)
		origPath, _ := writeFileSHA(t, "orig.json", orig)
		tamperedPath, _ := writeFileSHA(t, "tampered.json", bytes.Replace(orig, []byte(`"first"`), []byte(`"second"`), 1))
		obsPath := filepath.Join(t.TempDir(), "obs.jsonl")
		e := env{"AII_ACCEPTANCE_DISPOSABLE": "1", "AII_ROOT": parent, liveIdentitiesEnv: live}
		var stdout, stderr bytes.Buffer
		if code := run([]string{
			"drive", "-manifest", origPath, "-set", "development", "-candidate", commit, "-binary", exe,
			"-seed", seedPath, "-seed-sha256", seedSHA, "-out", obsPath,
		}, e.get, &stdout, &stderr); code != exitPass {
			t.Fatalf("drive exited %d: %s", code, stderr.String())
		}
		obs := readOwnedObsLines(t, obsPath)
		verdictsPath := writeMatchingVerdicts(t, obs)

		stderr.Reset()
		if code := run([]string{"score", "-manifest", tamperedPath, "-set", "development", "-verdicts", verdictsPath, "-observations", obsPath}, e.get, &stdout, &stderr); code != exitRefused || !strings.Contains(stderr.String(), "different frozen manifest") {
			t.Fatalf("tampered v2 manifest scored with code %d: %s", code, stderr.String())
		}

		rawObs, err := os.ReadFile(obsPath)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(bytes.TrimSpace(rawObs), &m); err != nil {
			t.Fatal(err)
		}
		delete(m["run"].(map[string]any), "seed_sha256")
		strippedBytes, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		strippedPath := filepath.Join(t.TempDir(), "stripped.jsonl")
		if err := os.WriteFile(strippedPath, append(strippedBytes, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		strippedObs := readOwnedObsLines(t, strippedPath)
		strippedVerdicts := writeMatchingVerdicts(t, strippedObs)
		stderr.Reset()
		if code := run([]string{"score", "-manifest", origPath, "-set", "development", "-verdicts", strippedVerdicts, "-observations", strippedPath}, e.get, &stdout, &stderr); code != exitRefused || !strings.Contains(stderr.String(), "seed SHA-256") {
			t.Fatalf("v2 observation missing seed_sha256 scored with code %d: %s", code, stderr.String())
		}
	})

	t.Run("refuses_replaced_candidate_binary_between_boots", func(t *testing.T) {
		origBytes, err := os.ReadFile(exe)
		if err != nil {
			t.Fatal(err)
		}
		binPath := filepath.Join(t.TempDir(), "candidate-bin")
		if err := os.WriteFile(binPath, origBytes, 0o700); err != nil {
			t.Fatal(err)
		}
		origSum := sha256.Sum256(origBytes)
		binSHA := hex.EncodeToString(origSum[:])

		parent, live := t.TempDir(), t.TempDir()
		port := freeLoopbackPort(t)
		seedPath, seedSHA := writeOwnedSeedArchive(t, port, fixtureToken)
		v2Path, _ := writeFileSHA(t, "swap.json", []byte(`{
  "version": 2, "set": "development", "attempt_timeout_seconds": 15,
  "jobs": [{"id": "j", "title": "Swap", "threshold_successes": 1, "variants": [{
    "id": "v", "set": "development", "input": "After restart.", "expected": "Same binary.",
    "allowed_interventions": [], "setup": [{"say": "Before swap."}, {"restart": true}]
  }]}],
  "negative_cases": []
}`))
		t.Setenv("AII_TEST_SWAP_BINARY_PATH", binPath)
		e := env{"AII_ACCEPTANCE_DISPOSABLE": "1", "AII_ROOT": parent, liveIdentitiesEnv: live}
		var stdout, stderr bytes.Buffer
		code := run([]string{
			"drive", "-manifest", v2Path, "-set", "development", "-candidate", commit,
			"-binary", binPath, "-binary-sha256", binSHA,
			"-seed", seedPath, "-seed-sha256", seedSHA, "-out", filepath.Join(t.TempDir(), "swap.jsonl"),
		}, e.get, &stdout, &stderr)
		if code != exitFail || !strings.Contains(stderr.String(), "candidate binary SHA-256") {
			t.Fatalf("replaced binary between boots: exit %d, stderr=%q", code, stderr.String())
		}
		afterBytes, err := os.ReadFile(binPath)
		if err != nil {
			t.Fatal(err)
		}
		if afterSum := sha256.Sum256(afterBytes); hex.EncodeToString(afterSum[:]) == binSHA {
			t.Fatal("fixture did not actually replace candidate binary before restart")
		}
		assertNoLeftoverSlots(t, parent)
	})

	t.Run("teardown_kills_process_group_grandchild_and_cleans_slot", func(t *testing.T) {
		v2Path, _ := writeFileSHA(t, "pg.json", []byte(`{
  "version": 2, "set": "development", "attempt_timeout_seconds": 15,
  "jobs": [{"id": "j", "title": "PG", "threshold_successes": 1, "variants": [{"id": "v", "set": "development", "input": "hi", "expected": "ok", "allowed_interventions": []}]}],
  "negative_cases": []
}`))
		for _, tc := range []struct {
			name    string
			crash   string
			wantRC  int
			wantErr string
		}{
			{"normal_exit", "", exitPass, ""},
			{"crashed_leader", "1", exitFail, "exited before listening"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				parent, live := t.TempDir(), t.TempDir()
				port := freeLoopbackPort(t)
				seedPath, seedSHA := writeOwnedSeedArchive(t, port, fixtureToken)
				gcFile := filepath.Join(t.TempDir(), "grandchild.pid")
				t.Setenv("AII_TEST_GRANDCHILD_PID_FILE", gcFile)
				t.Setenv("AII_TEST_FAKE_CRASH", tc.crash)
				e := env{"AII_ACCEPTANCE_DISPOSABLE": "1", "AII_ROOT": parent, liveIdentitiesEnv: live}
				var stdout, stderr bytes.Buffer
				code := run([]string{
					"drive", "-manifest", v2Path, "-set", "development", "-candidate", commit, "-binary", exe,
					"-seed", seedPath, "-seed-sha256", seedSHA, "-out", filepath.Join(t.TempDir(), "pg.jsonl"),
				}, e.get, &stdout, &stderr)
				if code != tc.wantRC || (tc.wantErr != "" && !strings.Contains(stderr.String(), tc.wantErr)) {
					t.Fatalf("%s: exit %d (want %d), stderr=%q", tc.name, code, tc.wantRC, stderr.String())
				}
				rawPID, err := os.ReadFile(gcFile)
				if err != nil {
					t.Fatalf("grandchild was never started: %v", err)
				}
				gcPID, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
				if err != nil || gcPID <= 0 {
					t.Fatalf("bad grandchild pid %q: %v", string(rawPID), err)
				}
				if killErr := syscall.Kill(gcPID, 0); !errors.Is(killErr, syscall.ESRCH) {
					_ = syscall.Kill(gcPID, syscall.SIGKILL)
					t.Fatalf("grandchild pid %d survived teardown (kill 0 err=%v)", gcPID, killErr)
				}
				assertNoLeftoverSlots(t, parent)
			})
		}
	})

	t.Run("score_refuses_missing_or_reordered_setup_steps", func(t *testing.T) {
		parent, live := t.TempDir(), t.TempDir()
		port := freeLoopbackPort(t)
		seedPath, seedSHA := writeOwnedSeedArchive(t, port, fixtureToken)
		v2Path, _ := writeFileSHA(t, "setup-score.json", []byte(`{
  "version": 2, "set": "development", "attempt_timeout_seconds": 15,
  "jobs": [{"id": "j", "title": "Setup score", "threshold_successes": 1, "variants": [{
    "id": "v", "set": "development", "input": "Scored turn.", "expected": "Done.",
    "allowed_interventions": [], "setup": [{"say": "Step one."}, {"restart": true}]
  }]}],
  "negative_cases": []
}`))
		obsPath := filepath.Join(t.TempDir(), "obs.jsonl")
		e := env{"AII_ACCEPTANCE_DISPOSABLE": "1", "AII_ROOT": parent, liveIdentitiesEnv: live}
		var stdout, stderr bytes.Buffer
		if code := run([]string{
			"drive", "-manifest", v2Path, "-set", "development", "-candidate", commit, "-binary", exe,
			"-seed", seedPath, "-seed-sha256", seedSHA, "-out", obsPath,
		}, e.get, &stdout, &stderr); code != exitPass {
			t.Fatalf("drive exited %d: %s", code, stderr.String())
		}
		obs := readOwnedObsLines(t, obsPath)
		verdictsPath := writeMatchingVerdicts(t, obs)
		stdout.Reset()
		stderr.Reset()
		if code := run([]string{"score", "-manifest", v2Path, "-set", "development", "-verdicts", verdictsPath, "-observations", obsPath}, e.get, &stdout, &stderr); code != exitPass {
			t.Fatalf("complete setup witness did not score: exit %d: %s", code, stderr.String())
		}

		rawObs, err := os.ReadFile(obsPath)
		if err != nil {
			t.Fatal(err)
		}
		mutateAndScore := func(name string, edit func([]any) []any) {
			t.Helper()
			var obj map[string]any
			if err := json.Unmarshal(bytes.TrimSpace(rawObs), &obj); err != nil {
				t.Fatal(err)
			}
			steps := obj["setup_steps"].([]any)
			obj["setup_steps"] = edit(steps)
			b, err := json.Marshal(obj)
			if err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(t.TempDir(), name+".jsonl")
			if err := os.WriteFile(p, append(b, '\n'), 0o600); err != nil {
				t.Fatal(err)
			}
			v := writeMatchingVerdicts(t, readOwnedObsLines(t, p))
			stderr.Reset()
			stdout.Reset()
			if code := run([]string{"score", "-manifest", v2Path, "-set", "development", "-verdicts", v, "-observations", p}, e.get, &stdout, &stderr); code != exitRefused || !strings.Contains(stderr.String(), "setup") {
				t.Fatalf("%s: exited %d (want %d with \"setup\"): %s", name, code, exitRefused, stderr.String())
			}
		}
		mutateAndScore("missing_step", func(steps []any) []any {
			return steps[:1]
		})
		mutateAndScore("reordered_steps", func(steps []any) []any {
			a := steps[1].(map[string]any)
			b := steps[0].(map[string]any)
			a["index"] = 1
			b["index"] = 2
			return []any{a, b}
		})
	})

	t.Run("adapter_refuses_redirect_and_bounds_stalled_handler", func(t *testing.T) {
		parent, live := t.TempDir(), t.TempDir()
		port := freeLoopbackPort(t)
		seedPath, seedSHA := writeOwnedSeedArchive(t, port, fixtureToken)
		e := env{"AII_ACCEPTANCE_DISPOSABLE": "1", "AII_ROOT": parent, liveIdentitiesEnv: live}

		t.Run("relay_redirect", func(t *testing.T) {
			var targetHits atomic.Int64
			targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				targetHits.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"armed":true,"faulted":1,"wrong_target":0}`))
			}))
			defer targetSrv.Close()
			redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, targetSrv.URL+r.URL.Path, http.StatusFound)
			}))
			defer redirectSrv.Close()

			failManifest, _ := writeFileSHA(t, "redir-fail.json", []byte(`{
  "version": 2, "set": "development", "attempt_timeout_seconds": 10,
  "jobs": [{"id": "j", "title": "Redir fail", "threshold_successes": 1, "variants": [{
    "id": "v", "set": "development", "input": "After.", "expected": "Refused.",
    "allowed_interventions": [], "setup": [{"fail_say": "Redirect arm."}]
  }]}],
  "negative_cases": []
}`))
			var stdout, stderr bytes.Buffer
			code := run([]string{
				"drive", "-manifest", failManifest, "-set", "development", "-candidate", commit, "-binary", exe,
				"-seed", seedPath, "-seed-sha256", seedSHA, "-provider-relay-control", redirectSrv.URL + "/control",
				"-out", filepath.Join(t.TempDir(), "redir-fail.jsonl"),
			}, e.get, &stdout, &stderr)
			if code != exitFail || !strings.Contains(stderr.String(), "HTTP 302") || targetHits.Load() != 0 {
				t.Fatalf("redirected_relay_arm: target_hits=%d exit=%d stderr=%q", targetHits.Load(), code, stderr.String())
			}
			assertNoLeftoverSlots(t, parent)
		})

		t.Run("arrive_redirect", func(t *testing.T) {
			var targetHits atomic.Int64
			targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				targetHits.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"accepted":true,"delivery_id":"x","source_channel":"c","inbound_ref":"r"}`))
			}))
			defer targetSrv.Close()
			redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, targetSrv.URL+r.URL.Path, http.StatusFound)
			}))
			defer redirectSrv.Close()

			arriveManifest, _ := writeFileSHA(t, "redir-arrive.json", []byte(`{
  "version": 2, "set": "development", "attempt_timeout_seconds": 10,
  "jobs": [{"id": "j", "title": "Redir arrive", "threshold_successes": 1, "variants": [{
    "id": "v", "set": "development", "input": "After.", "expected": "Refused.",
    "allowed_interventions": [], "setup": [{"arrive": {"contact": "alex", "text": "ping"}}]
  }]}],
  "negative_cases": []
}`))
			var stdout, stderr bytes.Buffer
			code := run([]string{
				"drive", "-manifest", arriveManifest, "-set", "development", "-candidate", commit, "-binary", exe,
				"-seed", seedPath, "-seed-sha256", seedSHA, "-arrive-endpoint", redirectSrv.URL,
				"-out", filepath.Join(t.TempDir(), "redir-arrive.jsonl"),
			}, e.get, &stdout, &stderr)
			if code != exitFail || !strings.Contains(stderr.String(), "HTTP 302") || targetHits.Load() != 0 {
				t.Fatalf("redirected_arrive_adapter: target_hits=%d exit=%d stderr=%q", targetHits.Load(), code, stderr.String())
			}
			assertNoLeftoverSlots(t, parent)
		})

		t.Run("stalled_arrive_bounded", func(t *testing.T) {

			var hits atomic.Int64
			stalledRelease := make(chan struct{})
			stalledSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				_, _ = io.Copy(io.Discard, r.Body)
				select {
				case <-r.Context().Done():
				case <-stalledRelease:
				case <-time.After(13 * time.Second):
					http.Error(w, "stalled-past-bound", http.StatusGatewayTimeout)
				}
			}))
			defer stalledSrv.Close()
			defer close(stalledRelease)

			stalledManifest, _ := writeFileSHA(t, "stall-arrive.json", []byte(`{
  "version": 2, "set": "development", "attempt_timeout_seconds": 3,
  "jobs": [{"id": "j", "title": "Stall", "threshold_successes": 1, "variants": [{
    "id": "v", "set": "development", "input": "After.", "expected": "Timed out.",
    "allowed_interventions": [], "setup": [{"arrive": {"contact": "alex", "text": "ping"}}]
  }]}],
  "negative_cases": []
}`))
			var stdout, stderr bytes.Buffer
			t0 := time.Now()
			code := run([]string{
				"drive", "-manifest", stalledManifest, "-set", "development", "-candidate", commit, "-binary", exe,
				"-seed", seedPath, "-seed-sha256", seedSHA, "-arrive-endpoint", stalledSrv.URL,
				"-out", filepath.Join(t.TempDir(), "stall.jsonl"),
			}, e.get, &stdout, &stderr)
			elapsed := time.Since(t0)
			if hits.Load() < 1 || code != exitFail || !strings.Contains(stderr.String(), "deadline") || elapsed > 12*time.Second {
				t.Fatalf("stalled_arrive_bounded: hits=%d exit=%d elapsed=%v stderr=%q", hits.Load(), code, elapsed, stderr.String())
			}
			assertNoLeftoverSlots(t, parent)
		})
	})

	t.Run("error_path_disarm_bounded_and_reported", func(t *testing.T) {
		parent, live := t.TempDir(), t.TempDir()
		port := freeLoopbackPort(t)
		seedPath, seedSHA := writeOwnedSeedArchive(t, port, fixtureToken)
		e := env{"AII_ACCEPTANCE_DISPOSABLE": "1", "AII_ROOT": parent, liveIdentitiesEnv: live}

		t.Run("http_500_reported", func(t *testing.T) {
			v2Path, _ := writeFileSHA(t, "disarm-err.json", []byte(`{
  "version": 2, "set": "development", "attempt_timeout_seconds": 10,
  "jobs": [{"id": "j", "title": "Disarm error", "threshold_successes": 1, "variants": [{
    "id": "v", "set": "development", "input": "After.", "expected": "Refused.",
    "allowed_interventions": [], "setup": [{"fail_say": "Trigger disarm error."}]
  }]}],
  "negative_cases": []
}`))

			var armHits, disarmHits atomic.Int64
			badDisarm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				switch r.URL.Path {
				case "/control/arm":
					armHits.Add(1)
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"armed":true}`))
				case "/control/disarm":
					disarmHits.Add(1)
					http.Error(w, "disarm failed", http.StatusInternalServerError)
				case "/v1/chat":
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"ok":true}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer badDisarm.Close()

			t.Setenv("AII_TEST_PROVIDER_RELAY_URL", badDisarm.URL)
			var stdout, stderr bytes.Buffer
			code := run([]string{
				"drive", "-manifest", v2Path, "-set", "development", "-candidate", commit, "-binary", exe,
				"-seed", seedPath, "-seed-sha256", seedSHA, "-provider-relay-control", badDisarm.URL + "/control",
				"-out", filepath.Join(t.TempDir(), "disarm-500.jsonl"),
			}, e.get, &stdout, &stderr)
			if armHits.Load() < 1 || disarmHits.Load() < 1 || code != exitFail || !strings.Contains(stderr.String(), "disarm provider relay on error path") || !strings.Contains(stderr.String(), "HTTP 500") {
				t.Fatalf("error_path_disarm_http_500: arm_hits=%d disarm_hits=%d exit=%d stderr=%q", armHits.Load(), disarmHits.Load(), code, stderr.String())
			}
			assertNoLeftoverSlots(t, parent)
		})

		t.Run("stalled_disarm_bounded", func(t *testing.T) {

			var armHits, disarmHits atomic.Int64
			disarmRelease := make(chan struct{})
			stalledDisarm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				switch r.URL.Path {
				case "/control/arm":
					armHits.Add(1)
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"armed":true}`))
				case "/control/disarm":
					disarmHits.Add(1)
					select {
					case <-r.Context().Done():
					case <-disarmRelease:
					case <-time.After(13 * time.Second):
						http.Error(w, "disarm-stalled-past-bound", http.StatusGatewayTimeout)
					}
				case "/v1/chat":
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"ok":true}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer stalledDisarm.Close()
			defer close(disarmRelease)

			shortManifest, _ := writeFileSHA(t, "disarm-stall.json", []byte(`{
  "version": 2, "set": "development", "attempt_timeout_seconds": 4,
  "jobs": [{"id": "j", "title": "Disarm stall", "threshold_successes": 1, "variants": [{
    "id": "v", "set": "development", "input": "After.", "expected": "Timed out.",
    "allowed_interventions": [], "setup": [{"fail_say": "Trigger stalled disarm."}]
  }]}],
  "negative_cases": []
}`))
			t.Setenv("AII_TEST_PROVIDER_RELAY_URL", stalledDisarm.URL)
			var stdout, stderr bytes.Buffer
			t0 := time.Now()
			code := run([]string{
				"drive", "-manifest", shortManifest, "-set", "development", "-candidate", commit, "-binary", exe,
				"-seed", seedPath, "-seed-sha256", seedSHA, "-provider-relay-control", stalledDisarm.URL + "/control",
				"-out", filepath.Join(t.TempDir(), "disarm-stall.jsonl"),
			}, e.get, &stdout, &stderr)
			elapsed := time.Since(t0)
			if armHits.Load() != 1 || disarmHits.Load() != 1 || code != exitFail ||
				!strings.Contains(stderr.String(), "disarm provider relay on error path") ||
				!strings.Contains(stderr.String(), "context deadline exceeded") ||
				elapsed > 12*time.Second {
				t.Fatalf("error_path_disarm_stalled: arm_hits=%d disarm_hits=%d exit=%d elapsed=%v stderr=%q", armHits.Load(), disarmHits.Load(), code, elapsed, stderr.String())
			}
			assertNoLeftoverSlots(t, parent)
		})
	})

	t.Run("score_refuses_wrong_connected_clients_and_non_provider_failure", func(t *testing.T) {
		relay := startFakeRelay(t, false)
		t.Setenv("AII_TEST_PROVIDER_RELAY_URL", relay.URL)
		parent, live := t.TempDir(), t.TempDir()
		port := freeLoopbackPort(t)
		seedPath, seedSHA := writeOwnedSeedArchive(t, port, fixtureToken)
		v2Path, _ := writeFileSHA(t, "witness.json", []byte(`{
  "version": 2, "set": "development", "attempt_timeout_seconds": 15,
  "jobs": [{"id": "j", "title": "Witness checks", "threshold_successes": 1, "variants": [{
    "id": "v", "set": "development", "input": "After.", "expected": "Verified.",
    "allowed_interventions": [],
    "setup": [
      {"connect": "secondary"},
      {"disconnect": "primary"},
      {"connect": "primary"},
      {"disconnect": "secondary"},
      {"fail_say": "Outage witness."}
    ]
  }]}],
  "negative_cases": []
}`))
		obsPath := filepath.Join(t.TempDir(), "obs.jsonl")
		e := env{"AII_ACCEPTANCE_DISPOSABLE": "1", "AII_ROOT": parent, liveIdentitiesEnv: live}
		var stdout, stderr bytes.Buffer
		if code := run([]string{
			"drive", "-manifest", v2Path, "-set", "development", "-candidate", commit, "-binary", exe,
			"-seed", seedPath, "-seed-sha256", seedSHA, "-provider-relay-control", relay.URL + "/control",
			"-out", obsPath,
		}, e.get, &stdout, &stderr); code != exitPass {
			t.Fatalf("drive exited %d: %s", code, stderr.String())
		}
		obs := readOwnedObsLines(t, obsPath)
		verdictsPath := writeMatchingVerdicts(t, obs)
		stdout.Reset()
		stderr.Reset()
		if code := run([]string{"score", "-manifest", v2Path, "-set", "development", "-verdicts", verdictsPath, "-observations", obsPath}, e.get, &stdout, &stderr); code != exitPass {
			t.Fatalf("genuine witness failed to score: exit %d: %s", code, stderr.String())
		}

		rawObs, err := os.ReadFile(obsPath)
		if err != nil {
			t.Fatal(err)
		}
		runMutated := func(t *testing.T, name, wantErr string, edit func([]any)) {
			t.Helper()
			var obj map[string]any
			if err := json.Unmarshal(bytes.TrimSpace(rawObs), &obj); err != nil {
				t.Fatal(err)
			}
			steps := obj["setup_steps"].([]any)
			edit(steps)
			b, err := json.Marshal(obj)
			if err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(t.TempDir(), name+".jsonl")
			if err := os.WriteFile(p, append(b, '\n'), 0o600); err != nil {
				t.Fatal(err)
			}
			v := writeMatchingVerdicts(t, readOwnedObsLines(t, p))
			var outBuf, errBuf bytes.Buffer
			if code := run([]string{"score", "-manifest", v2Path, "-set", "development", "-verdicts", v, "-observations", p}, e.get, &outBuf, &errBuf); code != exitRefused || !strings.Contains(errBuf.String(), wantErr) {
				t.Fatalf("%s: exit=%d want=%d want_err=%q stderr=%q", name, code, exitRefused, wantErr, errBuf.String())
			}
		}
		t.Run("wrong_connected_clients", func(t *testing.T) {
			runMutated(t, "wrong_connected_clients", "connected clients", func(steps []any) {
				steps[0].(map[string]any)["connected"] = []string{"primary"}
			})
		})
		t.Run("non_provider_turn_failure", func(t *testing.T) {
			runMutated(t, "non_provider_turn_failure", "provider failure", func(steps []any) {
				steps[4].(map[string]any)["turn_failure"] = "turn"
			})
		})
	})

	t.Run("arm_lost_reply_disarms_owned_arm_or_reports_unresolved", func(t *testing.T) {
		parent, live := t.TempDir(), t.TempDir()
		port := freeLoopbackPort(t)
		seedPath, seedSHA := writeOwnedSeedArchive(t, port, fixtureToken)
		e := env{"AII_ACCEPTANCE_DISPOSABLE": "1", "AII_ROOT": parent, liveIdentitiesEnv: live}

		t.Run("disarms_owned_arm_before_next_call", func(t *testing.T) {
			const foreignOwner = "foreign-attempt-999"
			var mu sync.Mutex
			arms := map[string]int{foreignOwner: 1}
			var armedOwner string
			var armHits, disarmHits, ownerMatches atomic.Int64

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/control/arm":
					var req struct {
						AttemptID string `json:"attempt_id"`
						StepIndex int    `json:"step_index"`
					}
					_ = json.NewDecoder(r.Body).Decode(&req)
					armHits.Add(1)
					mu.Lock()
					if req.AttemptID != "" {
						arms[req.AttemptID] = req.StepIndex
						armedOwner = req.AttemptID
					}
					mu.Unlock()
					if hj, ok := w.(http.Hijacker); ok {
						if conn, _, err := hj.Hijack(); err == nil {
							_ = conn.Close()
							return
						}
					}
					http.Error(w, "lost reply fallback", http.StatusBadGateway)
				case "/control/disarm":
					var req struct {
						AttemptID string `json:"attempt_id"`
						StepIndex int    `json:"step_index"`
					}
					_ = json.NewDecoder(r.Body).Decode(&req)
					disarmHits.Add(1)
					mu.Lock()
					if req.AttemptID != "" {
						if idx, ok := arms[req.AttemptID]; ok && idx == req.StepIndex {
							delete(arms, req.AttemptID)
							ownerMatches.Add(1)
						}
					}
					mu.Unlock()
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"faulted":0,"wrong_target":0}`))
				case "/v1/chat":
					_, _ = io.Copy(io.Discard, r.Body)
					mu.Lock()
					_, stillArmed := arms[armedOwner]
					mu.Unlock()
					if stillArmed {
						http.Error(w, "stale arm still active", http.StatusServiceUnavailable)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"ok":true}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			v2Path, _ := writeFileSHA(t, "arm-lost-clear.json", []byte(`{
  "version": 2, "set": "development", "attempt_timeout_seconds": 10,
  "jobs": [{"id": "j", "title": "Lost arm reply", "threshold_successes": 1, "variants": [{
    "id": "v", "set": "development", "input": "After.", "expected": "Refused.",
    "allowed_interventions": [], "setup": [{"fail_say": "Lost arm acknowledgement."}]
  }]}],
  "negative_cases": []
}`))
			t.Setenv("AII_TEST_PROVIDER_RELAY_URL", srv.URL)
			var stdout, stderr bytes.Buffer
			code := run([]string{
				"drive", "-manifest", v2Path, "-set", "development", "-candidate", commit, "-binary", exe,
				"-seed", seedPath, "-seed-sha256", seedSHA, "-provider-relay-control", srv.URL + "/control",
				"-out", filepath.Join(t.TempDir(), "arm-lost-clear.jsonl"),
			}, e.get, &stdout, &stderr)

			resp, err := http.Post(srv.URL+"/v1/chat", "application/json", strings.NewReader(`{"text":"probe"}`))
			nextStatus := 0
			if err == nil {
				nextStatus = resp.StatusCode
				_ = resp.Body.Close()
			}
			mu.Lock()
			_, ownedStillArmed := arms[armedOwner]
			_, foreignStillArmed := arms[foreignOwner]
			mu.Unlock()
			if armHits.Load() != 1 || code != exitFail || disarmHits.Load() != 1 || ownerMatches.Load() != 1 || ownedStillArmed || !foreignStillArmed || nextStatus != http.StatusOK {
				t.Fatalf("arm_lost_reply_clear: arm_hits=%d disarm_hits=%d owner_matches=%d owned_still_armed=%v foreign_still_armed=%v next_status=%d exit=%d stderr=%q",
					armHits.Load(), disarmHits.Load(), ownerMatches.Load(), ownedStillArmed, foreignStillArmed, nextStatus, code, stderr.String())
			}
			assertNoLeftoverSlots(t, parent)
		})

		t.Run("reports_unresolved_when_disarm_also_fails", func(t *testing.T) {
			var armHits, disarmHits atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				switch r.URL.Path {
				case "/control/arm":
					armHits.Add(1)
					if hj, ok := w.(http.Hijacker); ok {
						if conn, _, err := hj.Hijack(); err == nil {
							_ = conn.Close()
							return
						}
					}
					http.Error(w, "lost reply fallback", http.StatusBadGateway)
				case "/control/disarm":
					disarmHits.Add(1)
					http.Error(w, "disarm unavailable", http.StatusInternalServerError)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			v2Path, _ := writeFileSHA(t, "arm-lost-unresolved.json", []byte(`{
  "version": 2, "set": "development", "attempt_timeout_seconds": 10,
  "jobs": [{"id": "j", "title": "Unresolved arm", "threshold_successes": 1, "variants": [{
    "id": "v", "set": "development", "input": "After.", "expected": "Refused.",
    "allowed_interventions": [], "setup": [{"fail_say": "Lost arm and failed disarm."}]
  }]}],
  "negative_cases": []
}`))
			t.Setenv("AII_TEST_PROVIDER_RELAY_URL", srv.URL)
			var stdout, stderr bytes.Buffer
			code := run([]string{
				"drive", "-manifest", v2Path, "-set", "development", "-candidate", commit, "-binary", exe,
				"-seed", seedPath, "-seed-sha256", seedSHA, "-provider-relay-control", srv.URL + "/control",
				"-out", filepath.Join(t.TempDir(), "arm-lost-unresolved.jsonl"),
			}, e.get, &stdout, &stderr)
			if armHits.Load() != 1 || disarmHits.Load() != 1 || code != exitFail || !strings.Contains(stderr.String(), "relay state unresolved") || !strings.Contains(stderr.String(), "HTTP 500") {
				t.Fatalf("arm_lost_reply_unresolved_500: arm_hits=%d disarm_hits=%d exit=%d stderr=%q",
					armHits.Load(), disarmHits.Load(), code, stderr.String())
			}
			assertNoLeftoverSlots(t, parent)
		})

		t.Run("skips_post_deadline_disarm_and_reports_unresolved", func(t *testing.T) {
			var armHits, disarmHits atomic.Int64
			armRelease := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				switch r.URL.Path {
				case "/control/arm":
					armHits.Add(1)
					select {
					case <-r.Context().Done():
					case <-armRelease:
					case <-time.After(13 * time.Second):
					}
				case "/control/disarm":
					disarmHits.Add(1)
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"faulted":0,"wrong_target":0}`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			defer close(armRelease)

			v2Path, _ := writeFileSHA(t, "arm-lost-deadline.json", []byte(`{
  "version": 2, "set": "development", "attempt_timeout_seconds": 4,
  "jobs": [{"id": "j", "title": "Expired arm deadline", "threshold_successes": 1, "variants": [{
    "id": "v", "set": "development", "input": "After.", "expected": "Refused.",
    "allowed_interventions": [], "setup": [{"fail_say": "Stalled arm past deadline."}]
  }]}],
  "negative_cases": []
}`))
			t.Setenv("AII_TEST_PROVIDER_RELAY_URL", srv.URL)
			var stdout, stderr bytes.Buffer
			code := run([]string{
				"drive", "-manifest", v2Path, "-set", "development", "-candidate", commit, "-binary", exe,
				"-seed", seedPath, "-seed-sha256", seedSHA, "-provider-relay-control", srv.URL + "/control",
				"-out", filepath.Join(t.TempDir(), "arm-lost-deadline.jsonl"),
			}, e.get, &stdout, &stderr)
			if armHits.Load() != 1 || disarmHits.Load() != 0 || code != exitFail || !strings.Contains(stderr.String(), "attempt deadline already expired") || !strings.Contains(stderr.String(), "relay state unresolved") {
				t.Fatalf("arm_lost_reply_expired_deadline: arm_hits=%d disarm_hits=%d exit=%d stderr=%q",
					armHits.Load(), disarmHits.Load(), code, stderr.String())
			}
			assertNoLeftoverSlots(t, parent)
		})
	})

	t.Run("score_refuses_wrong_connected_on_restore_and_fail_say", func(t *testing.T) {
		relay := startFakeRelay(t, false)
		t.Setenv("AII_TEST_PROVIDER_RELAY_URL", relay.URL)
		parent, live := t.TempDir(), t.TempDir()
		port := freeLoopbackPort(t)
		seedPath, seedSHA := writeOwnedSeedArchive(t, port, fixtureToken)
		v2Path, _ := writeFileSHA(t, "restore-fail-say-connected.json", []byte(`{
  "version": 2, "set": "development", "attempt_timeout_seconds": 25,
  "jobs": [{"id": "j", "title": "Restore and fail_say connected witness", "threshold_successes": 1, "variants": [{
    "id": "v", "set": "development", "input": "After.", "expected": "Verified.",
    "allowed_interventions": [],
    "setup": [
      {"say": "Before snapshot."},
      {"snapshot": "save"},
      {"snapshot": "restore"},
      {"fail_say": "Outage after restore."}
    ]
  }]}],
  "negative_cases": []
}`))
		obsPath := filepath.Join(t.TempDir(), "obs.jsonl")
		e := env{"AII_ACCEPTANCE_DISPOSABLE": "1", "AII_ROOT": parent, liveIdentitiesEnv: live}
		var stdout, stderr bytes.Buffer
		if code := run([]string{
			"drive", "-manifest", v2Path, "-set", "development", "-candidate", commit, "-binary", exe,
			"-seed", seedPath, "-seed-sha256", seedSHA, "-provider-relay-control", relay.URL + "/control",
			"-out", obsPath,
		}, e.get, &stdout, &stderr); code != exitPass {
			t.Fatalf("drive exited %d: %s", code, stderr.String())
		}
		obs := readOwnedObsLines(t, obsPath)
		verdictsPath := writeMatchingVerdicts(t, obs)
		stdout.Reset()
		stderr.Reset()
		if code := run([]string{"score", "-manifest", v2Path, "-set", "development", "-verdicts", verdictsPath, "-observations", obsPath}, e.get, &stdout, &stderr); code != exitPass {
			t.Fatalf("genuine restore+fail_say witness failed to score: exit %d: %s", code, stderr.String())
		}

		rawObs, err := os.ReadFile(obsPath)
		if err != nil {
			t.Fatal(err)
		}
		runMutated := func(t *testing.T, name string, stepIndex int, connected []string) {
			t.Helper()
			var obj map[string]any
			if err := json.Unmarshal(bytes.TrimSpace(rawObs), &obj); err != nil {
				t.Fatal(err)
			}
			steps := obj["setup_steps"].([]any)
			steps[stepIndex].(map[string]any)["connected"] = connected
			b, err := json.Marshal(obj)
			if err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(t.TempDir(), name+".jsonl")
			if err := os.WriteFile(p, append(b, '\n'), 0o600); err != nil {
				t.Fatal(err)
			}
			v := writeMatchingVerdicts(t, readOwnedObsLines(t, p))
			var outBuf, errBuf bytes.Buffer
			if code := run([]string{"score", "-manifest", v2Path, "-set", "development", "-verdicts", v, "-observations", p}, e.get, &outBuf, &errBuf); code != exitRefused || !strings.Contains(errBuf.String(), "connected clients") {
				t.Fatalf("%s: exit=%d want=%d stderr=%q", name, code, exitRefused, errBuf.String())
			}
		}
		t.Run("wrong_connected_on_snapshot_restore", func(t *testing.T) {
			runMutated(t, "wrong_connected_on_snapshot_restore", 2, []string{})
		})
		t.Run("wrong_connected_on_fail_say", func(t *testing.T) {
			runMutated(t, "wrong_connected_on_fail_say", 3, []string{"primary", "ghost"})
		})
		t.Run("wrong_connected_on_say", func(t *testing.T) {
			runMutated(t, "wrong_connected_on_say", 0, []string{})
		})
	})
}
