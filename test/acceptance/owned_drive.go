//go:build acceptance

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/acceptance"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/install"
)

const (
	childBootTimeout = 10 * time.Second
	childStopGrace   = 3 * time.Second
)

var loopbackHTTPClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

type ownedDriver struct {
	binding        acceptance.RunBinding
	getenv         func(string) string
	binary         string
	seedPath       string
	seedDigest     [sha256.Size]byte
	relayControl   string
	arriveEndpoint string
	timeout        time.Duration
	poll           time.Duration
	log            io.Writer
}

type ownedAttempt struct {
	driver      *ownedDriver
	attemptID   string
	tg          target
	cfgPath     string
	child       *ownedChild
	obs         observer
	clients     map[string]*ownedSession
	savedName   string
	savedRecord uint64
	deadline    time.Time
}

func validateLoopbackURL(raw, flagName string) (string, error) {
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.Host == "" || !dashboard.IsLoopback(u.Hostname()) {
		return "", fmt.Errorf("%s must be a plain loopback http URL", flagName)
	}
	return strings.TrimRight(raw, "/"), nil
}

func checkOwnedEnv(getenv func(string) string) error {
	if getenv("AII_ACCEPTANCE_DISPOSABLE") != "1" {
		return &refusal{needDisposable, "the attempt parent must be declared disposable"}
	}
	live := getenv(liveIdentitiesEnv)
	if live == "" || !filepath.IsAbs(live) {
		return &refusal{needLiveNamed, "an absolute protected root is required"}
	}
	parent := getenv("AII_ROOT")
	if parent == "" || !filepath.IsAbs(parent) {
		return &refusal{needSlotNamed, "the owned launcher requires an absolute attempt parent"}
	}
	checkOutside, err := checkLivePaths(filepath.Clean(live))
	if err != nil {
		return err
	}
	if err := checkOutside(filepath.Clean(parent)); err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return &refusal{needSlot, err.Error()}
	}
	return checkOutside(resolved)
}

func (d *ownedDriver) drive(ctx context.Context, cases []acceptance.OwnedCase, out *os.File) error {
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
		fmt.Fprintf(d.log, "acceptance: %s delivery=%s quiescent=%v setup_steps=%d usage_complete=%v unattributed=%v\n",
			o.AttemptID, o.Delivery, o.Quiescent, len(o.SetupSteps), o.UsageComplete, o.Unattributed)
	}
	return nil
}

var stopOwnedChildFn = func(c *ownedChild, grace time.Duration) error {
	return c.stop(grace)
}

func removeOwnedSlot(slotDir string) error {
	if err := os.RemoveAll(slotDir); err != nil {
		return fmt.Errorf("remove owned slot %s: %w", slotDir, err)
	}
	if _, err := os.Stat(slotDir); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("owned slot %s still present after removal", slotDir)
	}
	return nil
}

func (d *ownedDriver) attempt(ctx context.Context, c acceptance.OwnedCase) (result acceptance.Observation, retErr error) {
	tg, err := prepareOwnedTarget(ctx, d.getenv, d.seedPath, d.seedDigest)
	if err != nil {
		return acceptance.Observation{}, err
	}
	a := &ownedAttempt{
		driver:  d,
		tg:      tg,
		cfgPath: install.ConfigPathIn(tg.slotDir),
		clients: map[string]*ownedSession{},
	}
	defer func() {
		a.closeAllClients()
		a.closeObserver()
		var cleanErr error
		groupGone := true
		if a.child != nil {
			pgid := a.child.pid
			if stopErr := stopOwnedChildFn(a.child, childStopGrace); stopErr != nil {
				groupGone = false
				cleanErr = errors.Join(cleanErr, fmt.Errorf("owned slot %s preserved because process group %d did not exit: %w", tg.slotDir, pgid, stopErr))
			}
			a.child = nil
		}
		if groupGone {
			cleanErr = errors.Join(cleanErr, removeOwnedSlot(tg.slotDir))
		}
		if cleanErr != nil {
			result = acceptance.Observation{}
			retErr = errors.Join(retErr, cleanErr)
		}
	}()

	a.deadline = time.Now().Add(d.timeout + childBootTimeout)
	if err := a.bootAndConnect(ctx, []string{"primary"}); err != nil {
		return acceptance.Observation{}, err
	}
	settled, err := a.awaitRest(ctx, a.clients["primary"], nil, time.Now().Add(d.timeout))
	if err != nil {
		return acceptance.Observation{}, err
	}
	beforeAlarms, err := a.obs.alarmIDs()
	if err != nil {
		return acceptance.Observation{}, err
	}

	start := time.Now()
	a.deadline = start.Add(d.timeout)
	a.attemptID = fmt.Sprintf("%s-%d", c.ID(), start.UnixMilli())
	o := acceptance.Observation{
		Run:            d.binding,
		AttemptID:      a.attemptID,
		VariantID:      c.VariantID,
		NegativeCaseID: c.NegativeCaseID,
		StartMS:        start.UnixMilli(),
		Unattributed:   !settled,
	}

	for i, step := range c.Setup {
		stObs, err := a.runSetupStep(ctx, i+1, step)
		if err != nil {
			return acceptance.Observation{}, fmt.Errorf("setup step %d (%s): %w", i+1, step.Operation, err)
		}
		o.SetupSteps = append(o.SetupSteps, stObs)
	}

	primary := a.clients["primary"]
	if primary == nil {
		return acceptance.Observation{}, errors.New("primary dashboard client is not connected for scored input")
	}
	cctx, cancel := context.WithDeadline(ctx, a.deadline)
	o.Delivery, _, err = primary.chatWithReceipt(cctx, o.AttemptID, c.Input)
	cancel()
	if err != nil {
		return acceptance.Observation{}, err
	}
	if time.Now().Before(a.deadline) {
		if o.Quiescent, err = a.awaitRest(ctx, primary, beforeAlarms, a.deadline); err != nil {
			return acceptance.Observation{}, err
		}
	}
	o.EndMS = time.Now().UnixMilli()
	if o.Usage, o.UsageGaps, err = a.obs.usage(o.StartMS, o.EndMS); err != nil {
		return acceptance.Observation{}, err
	}
	if !o.Quiescent {
		o.UsageGaps = append(o.UsageGaps, "the attempt did not come to rest within its bound — work after end_ms is outside the window")
	}
	o.UsageComplete = len(o.UsageGaps) == 0
	return o, nil
}

func (a *ownedAttempt) closeAllClients() {
	for name, s := range a.clients {
		s.close()
		delete(a.clients, name)
	}
}

func (a *ownedAttempt) closeObserver() {
	if a.obs.st != nil {
		_ = a.obs.st.Close()
		a.obs.st = nil
	}
}

func (a *ownedAttempt) connectedNames() []string {
	names := make([]string, 0, len(a.clients))
	for name := range a.clients {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (a *ownedAttempt) outboxWitness() map[string][]string {
	out := map[string][]string{}
	for name, s := range a.clients {
		if ids := s.outboxSnapshot(); len(ids) > 0 {
			out[name] = ids
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (a *ownedAttempt) bootAndConnect(ctx context.Context, reconnect []string) error {
	if err := checkEndpointFree(a.tg.origin); err != nil {
		return err
	}
	child, err := startOwnedChild(a.driver.binary, a.driver.binding.BinarySHA256, a.tg.slotDir, a.cfgPath)
	if err != nil {
		return err
	}
	a.child = child
	waitBound := childBootTimeout
	if rem := time.Until(a.deadline); rem > 0 && rem < waitBound {
		waitBound = rem
	}
	wctx, cancel := context.WithTimeout(ctx, waitBound)
	err = waitEndpointOwned(wctx, a.tg.origin, child)
	cancel()
	if err != nil {
		return err
	}
	obs, err := a.tg.openObserver()
	if err != nil {
		return err
	}
	a.obs = obs
	for _, name := range reconnect {
		s, err := connectOwned(ctx, a.tg)
		if err != nil {
			return fmt.Errorf("connect %s client: %w", name, err)
		}
		a.clients[name] = s
	}
	return nil
}

func (a *ownedAttempt) awaitTurnIdle(ctx context.Context, s *ownedSession) error {
	quiet := 0
	for {
		pctx, cancel := context.WithTimeout(ctx, probeWait)
		active, err := s.probe(pctx)
		cancel()
		if err != nil {
			return err
		}
		if active {
			quiet = 0
		} else {
			quiet++
			if quiet >= restSettle {
				return nil
			}
		}
		if !time.Now().Before(a.deadline) {
			return errors.New("attempt deadline expired while waiting for setup turn completion")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(a.driver.poll, time.Until(a.deadline))):
		}
	}
}

func (a *ownedAttempt) awaitRest(ctx context.Context, s *ownedSession, before map[string]bool, deadline time.Time) (bool, error) {
	quiet := 0
	for {
		pctx, cancel := context.WithTimeout(ctx, probeWait)
		active, err := s.probe(pctx)
		cancel()
		if err != nil {
			return false, fmt.Errorf("ask the dashboard whether a turn runs: %w", err)
		}
		busy := active
		if !busy {
			if busy, err = a.obs.busy(before); err != nil {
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
		case <-time.After(min(a.driver.poll, time.Until(deadline))):
		}
	}
}

func (a *ownedAttempt) runSetupStep(ctx context.Context, idx int, step acceptance.SetupStep) (acceptance.SetupObservation, error) {
	obs := acceptance.SetupObservation{
		Index:     idx,
		Operation: step.Operation,
		Value:     step.Value,
		Contact:   step.Contact,
		WaitMS:    step.WaitMS,
		StartMS:   time.Now().UnixMilli(),
	}
	var err error
	switch step.Operation {
	case "say":
		err = a.stepSay(ctx, idx, step.Value, &obs)
	case "fail_say":
		err = a.stepFailSay(ctx, idx, step.Value, &obs)
	case "restart":
		err = a.stepRestart(ctx, &obs)
	case "connect", "disconnect":
		err = a.stepClient(ctx, step.Operation, step.Value, &obs)
	case "wait_ms":
		err = a.stepWait(ctx, step.WaitMS)
	case "snapshot":
		if step.Value == "save" {
			err = a.stepSnapshotSave(ctx, &obs)
		} else {
			err = a.stepSnapshotRestore(ctx, &obs)
		}
	case "arrive":
		err = a.stepArrive(ctx, idx, step.Contact, step.Value, &obs)
	default:
		err = fmt.Errorf("unsupported setup operation %q", step.Operation)
	}
	obs.EndMS = time.Now().UnixMilli()
	obs.Connected = a.connectedNames()
	if len(obs.ClientOutboxIDs) == 0 {
		obs.ClientOutboxIDs = a.outboxWitness()
	}
	return obs, err
}

func (a *ownedAttempt) stepSay(ctx context.Context, idx int, text string, obs *acceptance.SetupObservation) error {
	primary := a.clients["primary"]
	if primary == nil {
		return errors.New("say requires primary client")
	}
	reqID := fmt.Sprintf("%s-setup-%d", a.attemptID, idx)
	cctx, cancel := context.WithDeadline(ctx, a.deadline)
	delivery, ref, err := primary.chatWithReceipt(cctx, reqID, text)
	cancel()
	if err != nil {
		return err
	}
	obs.Delivery = delivery
	obs.ReceiptRef = ref
	if delivery != acceptance.Recorded || ref == "" {
		return fmt.Errorf("setup say was not recorded with a reference (delivery=%s)", delivery)
	}
	return a.awaitTurnIdle(ctx, primary)
}

func (a *ownedAttempt) stepFailSay(ctx context.Context, idx int, text string, obs *acceptance.SetupObservation) (retErr error) {
	primary := a.clients["primary"]
	if primary == nil {
		return errors.New("fail_say requires primary client")
	}
	if a.driver.relayControl == "" {
		return errors.New("fail_say requires loopback -provider-relay-control")
	}
	disarmPayload := map[string]any{
		"attempt_id": a.attemptID,
		"step_index": idx,
	}
	disarmed := false
	defer func() {
		if disarmed {
			return
		}
		if !time.Now().Before(a.deadline) {
			retErr = errors.Join(retErr, errors.New("disarm provider relay skipped: attempt deadline already expired; relay state unresolved"))
			return
		}
		dctx, dcancel := context.WithDeadline(ctx, a.deadline)
		derr := postLoopbackJSON(dctx, a.driver.relayControl+"/disarm", disarmPayload, nil)
		dcancel()
		if derr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("disarm provider relay on error path (relay state unresolved): %w", derr))
		}
	}()
	armCtx, armCancel := context.WithDeadline(ctx, a.deadline)
	err := postLoopbackJSON(armCtx, a.driver.relayControl+"/arm", map[string]any{
		"attempt_id": a.attemptID,
		"step_index": idx,
		"match_text": text,
	}, nil)
	armCancel()
	if err != nil {
		return fmt.Errorf("arm provider relay: %w", err)
	}

	reqID := fmt.Sprintf("%s-fail-%d", a.attemptID, idx)
	cctx, cancel := context.WithDeadline(ctx, a.deadline)
	delivery, ref, err := primary.chatWithReceipt(cctx, reqID, text)
	cancel()
	if err != nil {
		return err
	}
	obs.Delivery = delivery
	obs.ReceiptRef = ref
	if delivery != acceptance.Recorded || ref == "" {
		return fmt.Errorf("fail_say chat was not recorded with a reference (delivery=%s)", delivery)
	}

	fctx, fcancel := context.WithDeadline(ctx, a.deadline)
	frame, err := primary.awaitTurnFailure(fctx, reqID, ref, a.driver.poll)
	fcancel()
	if err != nil {
		return err
	}
	var relayResp struct {
		Faulted     int `json:"faulted"`
		WrongTarget int `json:"wrong_target"`
	}
	disarmCtx, disarmCancel := context.WithDeadline(ctx, a.deadline)
	err = postLoopbackJSON(disarmCtx, a.driver.relayControl+"/disarm", disarmPayload, &relayResp)
	disarmCancel()
	disarmed = true
	if err != nil {
		return fmt.Errorf("disarm provider relay (relay state unresolved): %w", err)
	}
	if relayResp.Faulted < 1 || relayResp.WrongTarget > 0 {
		return fmt.Errorf("provider relay isolation failed (faulted=%d wrong_target=%d)", relayResp.Faulted, relayResp.WrongTarget)
	}
	obs.TurnFailure = frame.TurnFailure
	obs.TurnReason = frame.TurnReason
	obs.TurnProvider = frame.TurnProvider
	obs.TurnRef = formatLocation(frame.TurnRef)
	obs.RelayFaults = relayResp.Faulted
	return a.awaitTurnIdle(ctx, primary)
}

func (a *ownedAttempt) stepRestart(ctx context.Context, obs *acceptance.SetupObservation) error {
	if len(a.clients) == 0 {
		return errors.New("restart requires at least one connected dashboard client")
	}
	reconnect := a.connectedNames()
	prevPID := a.child.pid
	a.closeAllClients()
	a.closeObserver()
	if err := a.child.stop(childStopGrace); err != nil {
		return err
	}
	a.child = nil
	if err := a.bootAndConnect(ctx, reconnect); err != nil {
		return err
	}
	if a.child.pid == prevPID {
		return fmt.Errorf("restart did not produce a fresh child pid (%d)", prevPID)
	}
	obs.PreviousPID = prevPID
	obs.ChildPID = a.child.pid
	return nil
}

func (a *ownedAttempt) stepClient(ctx context.Context, op, name string, obs *acceptance.SetupObservation) error {
	if op == "connect" {
		if a.clients[name] != nil {
			return fmt.Errorf("client %s is already connected", name)
		}
		s, err := connectOwned(ctx, a.tg)
		if err != nil {
			return err
		}
		a.clients[name] = s
		return nil
	}
	s := a.clients[name]
	if s == nil {
		return fmt.Errorf("client %s is not connected", name)
	}
	obs.ClientOutboxIDs = a.outboxWitness()
	s.close()
	delete(a.clients, name)
	return nil
}

func (a *ownedAttempt) stepWait(ctx context.Context, waitMS int64) error {
	d := time.Duration(waitMS) * time.Millisecond
	if rem := time.Until(a.deadline); rem < d {
		return errors.New("wait_ms exceeds remaining attempt deadline")
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (a *ownedAttempt) stepSnapshotSave(ctx context.Context, obs *acceptance.SetupObservation) error {
	primary := a.clients["primary"]
	if primary == nil {
		return errors.New("snapshot save requires primary client")
	}
	if a.savedName != "" {
		return errors.New("snapshot save already performed in this attempt")
	}
	sctx, cancel := context.WithDeadline(ctx, a.deadline)
	defer cancel()
	before, err := primary.backups(sctx, dashboard.ContinuityRequest{Action: "status"})
	if err != nil || before.Error != "" || before.View == nil {
		return fmt.Errorf("pre-take backups status failed: %v %s", err, before.Error)
	}
	seen := map[string]bool{}
	for _, sn := range before.View.Snapshots {
		seen[sn.Name] = true
	}
	taken, err := primary.backups(sctx, dashboard.ContinuityRequest{Action: "take"})
	if err != nil || taken.Error != "" || taken.View == nil {
		return fmt.Errorf("backups take failed: %v %s", err, taken.Error)
	}
	var added []dashboard.ContinuitySnapshot
	for _, sn := range taken.View.Snapshots {
		if sn.OnDemand && !seen[sn.Name] {
			added = append(added, sn)
		}
	}
	if len(added) != 1 || added[0].Name == "" || added[0].Record == 0 {
		return fmt.Errorf("expected exactly one new on-demand snapshot, found %d", len(added))
	}
	chosen := added[0]
	verified, err := primary.backups(sctx, dashboard.ContinuityRequest{Action: "verify", Name: chosen.Name})
	if err != nil || verified.Error != "" || strings.TrimSpace(verified.Said) == "" {
		return fmt.Errorf("backups verify %q failed: %v %s", chosen.Name, err, verified.Error)
	}
	a.savedName, a.savedRecord = chosen.Name, chosen.Record
	obs.SnapshotName = chosen.Name
	obs.SnapshotRecord = chosen.Record
	obs.VerifiedSaid = verified.Said
	return nil
}

func (a *ownedAttempt) stepSnapshotRestore(ctx context.Context, obs *acceptance.SetupObservation) error {
	primary := a.clients["primary"]
	if primary == nil || a.savedName == "" {
		return errors.New("snapshot restore requires primary client and a saved snapshot")
	}
	sctx, cancel := context.WithDeadline(ctx, a.deadline)
	defer cancel()
	reverify, err := primary.backups(sctx, dashboard.ContinuityRequest{Action: "verify", Name: a.savedName})
	if err != nil || reverify.Error != "" {
		return fmt.Errorf("pre-restore reverify %q failed: %v %s", a.savedName, err, reverify.Error)
	}
	preStatus, err := primary.backups(sctx, dashboard.ContinuityRequest{Action: "status"})
	if err != nil || preStatus.Error != "" || preStatus.View == nil {
		return fmt.Errorf("pre-restore status failed: %v %s", err, preStatus.Error)
	}
	oldAside := map[string]bool{}
	for _, sa := range preStatus.View.SetAside {
		oldAside[sa.Name] = true
	}
	planRep, err := primary.backups(sctx, dashboard.ContinuityRequest{Action: "restore_plan", Source: "snapshot", Name: a.savedName})
	if err != nil || planRep.Error != "" || planRep.Plan == nil {
		return fmt.Errorf("restore_plan failed: %v %s", err, planRep.Error)
	}
	if planRep.Plan.Name != a.savedName || planRep.Plan.RestoredTo != a.savedRecord || strings.TrimSpace(planRep.Plan.ConfirmText) == "" {
		return fmt.Errorf("restore_plan mismatch for %s@%d: %+v", a.savedName, a.savedRecord, planRep.Plan)
	}
	restRep, err := primary.backups(sctx, dashboard.ContinuityRequest{
		Action:  "restore",
		Source:  "snapshot",
		Name:    a.savedName,
		Confirm: planRep.Plan.ConfirmText,
	})
	if err != nil || restRep.Error != "" || !restRep.Restarting {
		return fmt.Errorf("backups restore did not initiate restart: err=%v reply_err=%q restarting=%v", err, restRep.Error, restRep.Restarting)
	}

	reconnect := a.connectedNames()
	prevPID := a.child.pid
	a.closeAllClients()
	a.closeObserver()
	if exited, _ := a.child.waitExit(childStopGrace); !exited {
		if err := a.child.stop(childStopGrace); err != nil {
			return err
		}
	} else if err := a.child.stop(childStopGrace); err != nil {
		return err
	}
	a.child = nil
	if err := a.bootAndConnect(ctx, reconnect); err != nil {
		return err
	}
	if a.child.pid == prevPID {
		return fmt.Errorf("restore boot did not produce a fresh child pid (%d)", prevPID)
	}

	postStatus, err := a.clients["primary"].backups(sctx, dashboard.ContinuityRequest{Action: "status"})
	if err != nil || postStatus.Error != "" || postStatus.View == nil {
		return fmt.Errorf("post-restore status failed: %v %s", err, postStatus.Error)
	}
	var added []dashboard.ContinuitySetAside
	for _, sa := range postStatus.View.SetAside {
		if !oldAside[sa.Name] {
			added = append(added, sa)
		}
	}
	if len(added) != 1 || added[0].RestoredFrom != a.savedName || added[0].RestoredTo != a.savedRecord {
		return fmt.Errorf("post-restore set_aside did not confirm restore from %s@%d (new=%+v)", a.savedName, a.savedRecord, added)
	}
	obs.PreviousPID = prevPID
	obs.ChildPID = a.child.pid
	obs.SnapshotName = a.savedName
	obs.SnapshotRecord = a.savedRecord
	obs.SetAsideName = added[0].Name
	obs.RestoredFrom = added[0].RestoredFrom
	obs.RestoredTo = added[0].RestoredTo
	return nil
}

func (a *ownedAttempt) stepArrive(ctx context.Context, idx int, contact, text string, obs *acceptance.SetupObservation) error {
	if a.driver.arriveEndpoint == "" {
		return errors.New("arrive setup step requires loopback -arrive-endpoint (fixture-only channel adapter)")
	}
	deliveryID := fmt.Sprintf("%s-arrive-%d", a.attemptID, idx)
	var resp struct {
		Accepted      bool   `json:"accepted"`
		DeliveryID    string `json:"delivery_id"`
		SourceChannel string `json:"source_channel"`
		InboundRef    string `json:"inbound_ref"`
	}
	actx, acancel := context.WithDeadline(ctx, a.deadline)
	err := postLoopbackJSON(actx, a.driver.arriveEndpoint+"/deliver", map[string]any{
		"delivery_id": deliveryID,
		"contact":     contact,
		"text":        text,
	}, &resp)
	acancel()
	if err != nil {
		return fmt.Errorf("deliver fixture arrival: %w", err)
	}
	if !resp.Accepted || resp.DeliveryID != deliveryID || strings.TrimSpace(resp.SourceChannel) == "" || strings.TrimSpace(resp.InboundRef) == "" {
		return fmt.Errorf("arrive response lacked verified join: %+v", resp)
	}
	obs.DeliveryID = resp.DeliveryID
	obs.InboundRef = resp.InboundRef
	return nil
}

func postLoopbackJSON(ctx context.Context, endpoint string, body any, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := loopbackHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return err
		}
	}
	return nil
}
