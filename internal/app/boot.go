package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/aiii-dot-id/aii-os/internal/broker"
	"github.com/aiii-dot-id/aii-os/internal/cognitive"
	"github.com/aiii-dot-id/aii-os/internal/continuity"
	"github.com/aiii-dot-id/aii-os/internal/conversation"
	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/genesis"
	"github.com/aiii-dot-id/aii-os/internal/hostcap"
	"github.com/aiii-dot-id/aii-os/internal/identity"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
	"github.com/aiii-dot-id/aii-os/internal/prompt"
	"github.com/aiii-dot-id/aii-os/internal/ring"
	"github.com/aiii-dot-id/aii-os/internal/sections"
	"github.com/aiii-dot-id/aii-os/internal/store"
	"github.com/aiii-dot-id/aii-os/internal/tools"
	"github.com/aiii-dot-id/aii-os/internal/updates"
	"github.com/aiii-dot-id/aii-os/internal/witness"
)

func (a *App) ensureRing5Policy() *firewall.Policy {
	if a.ring5Policy == nil {
		a.ring5Policy = firewall.DefaultPolicy()
	}
	return a.ring5Policy
}

func (f *foundingState) platformRing5() string {
	if f.ring5Content != "" {
		return f.ring5Content
	}
	return f.currentFounding().ring5Content
}

func (a *App) loadRing5() {
	platform := a.platformRing5()
	if platform == "" {
		if err := a.rings.Set(ring.Ring5, nil); err != nil {
			logsink.Error("ring.refusal", "Ring 5 not cleared: %v", err)
		}
		logsink.Warn("ring.refusal", "Ring 5 unavailable — no posture content loaded")
		return
	}
	policy := a.ensureRing5Policy()

	size := 0
	if err := a.rings.SetFrom(ring.Ring5, func() *ring.RingContent {
		content := platform + "\n\n" + policy.LocalFloor()

		if a.toolReg != nil {
			if extra := a.toolReg.RootsInForce(); len(extra) > 0 {
				content += "\n\nGranted roots — your operator has widened your reach. You may also read and work under these directories (use ABSOLUTE paths):\n"
				for _, root := range extra {
					content += "- " + root + "\n"
				}
			}
		}
		floorStep("read")
		size = len(content)
		return &ring.RingContent{Level: ring.Ring5, Content: content}
	}); err != nil {
		logsink.Error("ring.refusal", "Ring 5 not set: %v", err)
	}

	logsink.Info("ring.start", "Ring 5 loaded: platform bundle + local floor (%d bytes)", size)
}

func tlsDirFor(cfg Config) string {
	if !cfg.Dashboard.TLS {
		return ""
	}
	return filepath.Join(filepath.Dir(cfg.Identity.LedgerPath), "tls")
}

func schemaRefusal(err error, armed bool) (string, bool) {
	var shape *store.ShapeError
	var undeclared *store.UndeclaredObjectError
	var rows *store.RowsRefusedError
	var refusal error
	switch {
	case errors.As(err, &shape):
		refusal = shape
	case errors.As(err, &undeclared):
		refusal = undeclared
	case errors.As(err, &rows):
		refusal = rows
	default:
		return "", false
	}
	detail := refusal.Error()
	if armed {
		detail += rollbackArmedSays
	}
	return detail, true
}

type bootStopped struct {
	step string
	err  error
}

func (e *bootStopped) Error() string { return e.step + ": " + e.err.Error() }
func (e *bootStopped) Unwrap() error { return e.err }

func stopped(step string, err error) error { return &bootStopped{step: step, err: err} }

func (a *App) couldNotStart(cfg Config, failed *error) bool {
	var step *bootStopped
	if !errors.As(*failed, &step) || errors.Is(*failed, ledger.ErrLedgerInUse) ||
		errors.Is(*failed, context.Canceled) || errors.Is(*failed, context.DeadlineExceeded) {
		return false
	}
	if _, safe := a.SafeMode(); safe {
		return false
	}

	armed, moment := a.endsForRollback(cfg), mayPassByItself(step.err)

	if (armed || moment) && endedStartsRestart {
		return false
	}

	said := strings.ReplaceAll((*failed).Error(), "\n", "; ")
	logsink.Error("boot.refusal", "THIS START STOPPED AT A STEP IT COULD NOT COMPLETE — entering BOOT-SAFE (minimal, read-only): %s", said)

	var arm func()
	if armed || moment || passesWithTime(step.err) {
		var retry string
		retry, arm = a.planStartRetry(armed)
		said += retry
	}
	a.rings = nil
	if err := a.startSafeBoot(safeCouldNotStart, said); err != nil {
		*failed = errors.Join(*failed, fmt.Errorf("the page for a start that could not complete did not start either: %w", err))
		return false
	}
	if arm != nil {
		arm()
	}
	*failed = nil
	return true
}

func mayPassByItself(err error) bool {
	if store.MayPass(err) {
		return true
	}
	return anyErrno(err, func(errno syscall.Errno) bool {
		switch errno {
		case syscall.EAGAIN, syscall.EINTR, syscall.EBUSY, syscall.ETIMEDOUT:
			return true
		}
		return false
	})
}

func (a *App) endsForRollback(cfg Config) bool {
	return updates.RollbackArmed(filepath.Dir(a.claimedLedgerPath(cfg)))
}

func witnessSafeTrigger(ce *witness.ConflictError) safeTrigger {
	if ce.Local {
		return safeWitnessConflict
	}
	return safeWitnessSays
}

func keptWitnessAnswer(cfg Config) (safeTrigger, string, error) {
	kc, err := witness.ReadKeptConflict(filepath.Dir(cfg.Identity.LedgerPath))
	if errors.Is(err, witness.ErrKeptConflictUnread) {
		return safeWitnessSays, fmt.Sprintf("%v: what the witness said is not known, so it is not taken as absent", err), nil
	}
	if err != nil {
		return 0, "", err
	}
	if kc == nil || !kc.Of(cfg.Witness.URL) {
		return 0, "", nil
	}
	t := safeWitnessSays
	if kc.Local {
		t = safeWitnessConflict
	}
	return t, fmt.Sprintf("witness rollback/fork conflict, kept beside the ledger (%s) since %s, when the record ended at record %d: %s", witness.ConflictFileName, kc.KeptAt, kc.Record, kc.Answer), nil
}

func applyRoots(reg *tools.Registry, cfg Config) {
	reg.SetFirstBootRoots(defaultConfig().Tools.ExtraRoots)
	reg.SetExtraRoots(cfg.Tools.ExtraRoots)
}

func (a *App) newToolRegistry(cfg Config) (*tools.Registry, error) {
	reg := tools.NewRegistry(cfg.Tools.CWD, a.ensureRing5Policy(), tools.Timeouts{
		ShellSeconds:    cfg.Tools.ShellTimeoutSeconds,
		WebFetchSeconds: cfg.Tools.WebFetchTimeoutSeconds,
	})
	if err := checkNameOwners(reg); err != nil {
		return nil, err
	}
	a.applyLocalFetch(cfg, reg)
	reg.SetWebFetchMaxBytes(func() int { return webFetchMaxBytesSetting.n(a.configSnapshot()) })

	reg.SetHoldSource(a.Hold)

	reg.SetShellWallPlaces(func() ([]*firewall.Rule, error) {
		cfg := a.configSnapshot()
		return shellWallPlaces(cfg.Tools.CWD, a.activeConfig(cfg), a.grantedRoots())
	})

	reg.SetShellWallSettings(func() tools.ShellWallSettings {
		c := a.configSnapshot().Tools
		return tools.ShellWallSettings{Devices: c.ShellWallDevices, StartSeconds: c.WallStartSeconds}
	})

	reg.SetShellWindowsUTF8(func() bool { return a.configSnapshot().Tools.shellWindowsUTF8() })
	if err := applyDisabledTools(reg, cfg.Tools.Disabled); err != nil {
		return nil, err
	}
	return reg, nil
}

func (a *App) wireVoiceSinks() {
	a.voiceEventSink = a.dashboard.BroadcastVoiceEvent
	a.voiceRetiredSink = a.dashboard.VoiceSessionRetired
	a.voiceControlSink = a.dashboard.DeliverVoiceControl
	a.voiceReplySink = a.dashboard.BroadcastVoiceReply
	a.voiceHushSink = a.dashboard.BroadcastVoiceHush
	a.voicePageLive = a.dashboard.LivePageVoiceSession

	a.dashboard.SetVoiceSessionsForgotten(a.forgetVoiceSessions)
}

func (a *App) startLive() error { return a.startLiveMode(false) }

func (a *App) startLiveForSwap() error { return a.startLiveMode(true) }

func (a *App) swapToLiveDashboard() {
	a.dashboard.SwapHandler(a.buildLiveHandler())
	a.dashboard.ReleasePendingConfigBroadcast(true)
}

func (a *App) startLiveMode(holdUntilSwap bool) (retErr error) {
	s := liveStart{cfg: a.configSnapshot(), holdUntilSwap: holdUntilSwap}
	a.birth, a.verifiedName, a.walkVerified = birthRead{}, birthRead{}, false

	release, err := a.claimStartup(filepath.Dir(s.cfg.Identity.LedgerPath), s.cfg.Identity.DBPath)
	if err != nil {
		return err
	}
	defer func() {

		if retErr != nil && a.couldNotStart(s.cfg, &retErr) {
			return
		}
		if retErr != nil {
			release()
		}
	}()
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, a.closeLiveResources())
		}
	}()
	if holdUntilSwap && a.dashboard != nil {
		s.releasePendingBroadcast = a.holdPendingConfigBroadcast()
	}
	defer func() {
		if s.releasePendingBroadcast != nil {
			s.releasePendingBroadcast(false)
		}
	}()

	for _, step := range liveSteps {
		done, err := step(a, &s)
		if done || err != nil {
			if err == nil && s.holdUntilSwap {
				s.releasePendingBroadcast = nil
			}
			return err
		}
	}
	if s.holdUntilSwap {
		s.releasePendingBroadcast = nil
	}
	return nil
}

type liveStart struct {
	cfg                     Config
	kp                      *crypto.KeyPair
	settle                  continuity.RestoreSettlement
	owed                    bool
	settledBefore           bool
	lg                      *ledger.Ledger
	birth                   *ledger.Event
	st, opened              *store.Store
	cc                      llm.ClientConfig
	llmEntry                providerEntry
	promptBudget            int
	budgetSrc               budgetSource
	toolReg                 *tools.Registry
	door                    *ledgerAdapter
	anchorer                *witness.Anchorer
	bgCtx                   context.Context
	holdUntilSwap           bool
	releasePendingBroadcast func(broadcast bool)
}

var liveSteps = [...]func(*App, *liveStart) (bool, error){
	(*App).settleUpdateAndConfig,
	(*App).loadIdentityKey,
	(*App).restoreAndFindRecord,
	(*App).openRecord,
	(*App).admitRing5,
	(*App).openStore,
	(*App).sealRing0,
	(*App).activateStore,
	(*App).restoreRings,
	(*App).resolveSubstrate,
	(*App).wireConversation,
	(*App).openDoor,
	(*App).wireWitness,
	(*App).activatePlugins,
	(*App).wireEngine,
	(*App).settleBootState,
	(*App).buildUpdateChecker,
	(*App).startLiveDashboard,
	(*App).wireCognition,
	(*App).startBackgroundOwners,
	(*App).goLiveAndWatch,
	(*App).markBootHealthy,
}

func (a *App) settleUpdateAndConfig(s *liveStart) (done bool, err error) {
	cfg := s.cfg

	if sr := hostcap.Can(hostcap.SelfReplace); sr.Available {
		rolled := updates.CheckRollback(filepath.Dir(a.claimedLedgerPath(cfg)))

		if rolled == "" {
			keepConfigUnderUpdate(cfg.SourcePath, Current(), updates.UnsettledBesideProgram(filepath.Dir(a.claimedLedgerPath(cfg))))
		}
		putBack := func() error { return putBackConfigKept(cfg.SourcePath, Current(), true) }
		if err := afterRollback(rolled, putBack, a.releaseIdentityClaim, reexecSelf); err != nil {
			return true, err
		}
		if rolled != "" {

			os.Exit(0)
		}
	} else {
		logsink.Info("updates.decision", "rollback machinery idle on this host — %s", sr.Reason)
	}

	a.stripShipped()
	s.cfg = a.configSnapshot()

	a.seedHomeDocs()
	return false, nil
}

func (a *App) loadIdentityKey(s *liveStart) (done bool, err error) {
	cfg := s.cfg

	if n := takeStartAttempt(); n > 0 {
		a.startAttempt = n
	}

	a.continuity.SweepKeyCheckScratch(a.claimedContinuitySettings(cfg))

	if wrapped, err := crypto.WrapKeyFile(a.claimedKeyPath(cfg)); err != nil {
		return true, fmt.Errorf("wrap the identity key: %w", err)
	} else if wrapped {
		logsink.Warn("boot.decision", "the identity's key at %s is now wrapped by this phone's keystore (%s), and the copy in the clear is gone", cfg.Identity.KeyPath, crypto.DeviceKeyHolder())
	}
	kp, err := loadKeyPair(a.claimedKeyPath(cfg))

	var custody *crypto.KeyCustodyError
	if errors.As(err, &custody) && custody.Reason == crypto.KeystoreFailed {
		return true, fmt.Errorf("load identity key: %w", err)
	}
	if err != nil {
		return true, a.stopWithoutKey(cfg, err)
	}
	a.keyPair = kp
	keyOrigin := a.claimedKeyPath(cfg)
	a.keyOrigin.Store(&keyOrigin)
	s.kp = kp
	return false, nil
}

func (a *App) stopWithoutKey(cfg Config, err error) error {

	artifact, aerr := recordPlace(a.claimedLedgerPath(cfg))

	if aerr != nil {
		return stopped("load identity key", errors.Join(err, fmt.Errorf("the record's place at %s cannot be inspected: %w", cfg.Identity.LedgerPath, aerr)))
	}
	if artifact != "" && !a.endsForRollback(cfg) {
		logsink.Error("boot.refusal", "THE IDENTITY'S KEY DID NOT LOAD AND ITS RECORD IS HERE — entering BOOT-SAFE (minimal, read-only): %v", err)
		detail := fmt.Sprintf("the key at %s did not load: %v; the record is at %s", cfg.Identity.KeyPath, err, artifact)

		trigger, cause := safeKeyMissing, err
		if _, _, nerr := namedKey(a.claimedLedgerPath(cfg)); nerr != nil {
			if genesis.RecordUnread(nerr) {
				detail += fmt.Sprintf("; the record does not read either: %v", nerr)
				cause = errors.Join(err, nerr)
			} else {
				trigger = safeKeyUnnamed
				detail += fmt.Sprintf("; the record does not name the key that signs it: %v", nerr)
			}
		}

		var arm func()
		if trigger == safeKeyMissing && onlyFailedReads(cause) && passesWithTime(cause) {
			var retry string
			retry, arm = a.planStartRetry(false)
			detail += retry
		}
		if err := a.startSafeBoot(trigger, detail); err != nil {
			return err
		}
		if arm != nil {
			arm()
		}
		return nil
	}

	if artifact == "" && !a.endsForRollback(cfg) && a.continuity.HoldsRestoreSource(a.claimedContinuitySettings(cfg)) {
		logsink.Error("boot.refusal", "NO RECORD AT %s AND THE IDENTITY'S KEY DID NOT LOAD — entering BOOT-SAFE (minimal, read-only): a snapshot or a set kept aside is here: %v", cfg.Identity.LedgerPath, err)
		return a.startSafeBoot(safeRecordAndKeyMissing, fmt.Sprintf("no record at %s, and the key at %s did not load: %v", cfg.Identity.LedgerPath, cfg.Identity.KeyPath, err))
	}

	if a.endsForRollback(cfg) {
		return stopped("load identity key", err)
	}
	return fmt.Errorf("load identity key: %w", err)
}

func (a *App) restoreAndFindRecord(s *liveStart) (done bool, err error) {
	cfg := s.cfg
	kp := s.kp

	if err := a.continuity.PerformPendingRestore(context.Background(), a.claimedContinuitySettings(cfg), kp); err != nil {
		logsink.Error("boot.refusal", "A RESTORE DID NOT FINISH — entering BOOT-SAFE (minimal, read-only): %v", err)
		return true, a.startSafeBoot(safeRestore, err.Error())
	}

	settle, owed, err := continuity.ReadRestoreSettlement(a.claimedContinuitySettings(cfg))
	if err != nil {
		logsink.Error("boot.refusal", "A RESTORE'S SETTLEMENT DOES NOT READ — entering BOOT-SAFE (minimal, read-only): %v", err)
		return true, a.startSafeBoot(safeRestore, err.Error())
	}

	if artifact, err := ledger.RecordArtifact(a.claimedLedgerPath(cfg)); err != nil {
		return true, stopped("inspect the identity record", err)
	} else if artifact == "" {
		if a.endsForRollback(cfg) {
			return true, stopped("inspect the identity record", fmt.Errorf("no record at %s, and an update installed this version just before this start: the next start restores the previous version", cfg.Identity.LedgerPath))
		}
		logsink.Error("boot.refusal", "NO RECORD AT %s — entering BOOT-SAFE (minimal, read-only): the key is here, and a snapshot or a set kept aside can be restored from the page", cfg.Identity.LedgerPath)
		return true, a.startSafeBoot(safeRecordMissing, fmt.Sprintf("no record at %s", cfg.Identity.LedgerPath))
	}
	s.settle, s.owed = settle, owed
	return false, nil
}

func (a *App) openRecord(s *liveStart) (done bool, err error) {
	cfg := s.cfg
	kp := s.kp
	lg, birth, err := a.openVerifiedRecord(cfg, kp)
	if lg == nil {
		return true, err
	}

	if t, detail, err := keptWitnessAnswer(a.claimedIdentityConfig(cfg)); err != nil {
		return true, stopped("read the witness's answer kept beside the ledger", err)
	} else if t != 0 {
		logsink.Error("boot.refusal", "THE WITNESS'S ANSWER THAT THIS RECORD MOVED BACK OR SPLIT IS KEPT BESIDE THE LEDGER — entering BOOT-SAFE (minimal, read-only): %s", detail)
		return true, a.holdOnKeptWitnessAnswer(a.claimedIdentityConfig(cfg), kp, t, detail)
	}
	s.lg, s.birth = lg, birth
	return false, nil
}

func (a *App) admitRing5(s *liveStart) (done bool, err error) {
	cfg := s.cfg

	if a.platformRing5() == "" {
		if cfg.Genesis.FirewallURL == "" {
			return true, a.startSafeBoot(safeRing5, "security_posture.absent: no Ring 5 server is configured")
		}
		gc := cfg.Genesis.clientForDataDir(a.lifetime(), a.ring5ObservedDir(cfg))
		r5, manifest, err := gc.FetchRing5WithRetirement()
		if err != nil && a.lifetime().Err() != nil {

			return true, fmt.Errorf("the start ended before Ring 5 was fetched: %w", errStopping)
		}
		if err != nil {
			detail := fmt.Sprintf("security_posture.verify_fail: required Ring 5 unavailable or unverifiable: %v", err)

			if refusedCertificate(err) {
				return true, a.startSafeBoot(safeRing5Refused, detail)
			}

			if notAnswered(err) {
				if a.endsForRollback(cfg) {
					return true, stopped("fetch Ring 5", err)
				}
				return true, a.waitForRing5(cfg, detail)
			}

			return true, a.startSafeBoot(safeRing5, detail)
		}
		a.ring5Content = r5.Content
		logsink.Info("ring.start", "Ring 5 fetched from %s (%d bytes), version %s, bundle %s", cfg.Genesis.FirewallURL, len(a.ring5Content), manifest.ArtifactVersion, manifest.ArtifactHash)
	}
	return false, nil
}

func (a *App) openStore(s *liveStart) (done bool, err error) {
	cfg := s.cfg
	lg := s.lg

	st, err := openForStartup(context.Background(), a.claimedDBPath(cfg),
		store.MirrorHead{Seq: lg.LastSeq(), Hash: lg.LastHash()},
		func(yield func(*ledger.Event) error) error { return recordStream(a.claimedLedgerPath(cfg), yield) })
	if err != nil {
		return true, a.storeOpenRefusal(cfg, err)
	}
	a.store = st
	a.bootDropped = st.DroppedSuccessors()
	s.st, s.opened = st, st
	st.SetWorkObserver(a.workObserved)

	if err := broker.ClearOrphanTempFiles(filepath.Join(identityDataDir(a.claimedLedgerPath(cfg)), "plugins-data")); err != nil {
		logsink.Warn("plugins.error", "orphan temporary files retained: %v", err)
	}
	if err := a.importLegacyContacts(saveConfig); err != nil {
		logsink.Warn("config.error", "historical contacts were not fully imported: %v; retained source is available for retry; normal startup continues", err)
	}
	st.SetOperatorASCII(cfg.Dashboard.OperatorASCII != nil && *cfg.Dashboard.OperatorASCII)
	st.SetOperatorVoices(cfg.Speech.OperatorSpeakers)
	st.SetSelfModelMaxTokens(cfg.Prompt.SelfModelMaxTokens)
	st.SetRing2EvidenceChars(cfg.Prompt.Ring2EvidenceMaxChars)
	st.SetCharterMaxTokens(cfg.Prompt.CharterMaxTokens)
	st.SetToolResultRunes(cfg.Record.ToolResultRunes)
	return false, nil
}

func (a *App) storeOpenRefusal(cfg Config, err error) error {
	var ahead *store.MirrorAheadError
	var unreadable *store.MirrorReadError
	if errors.As(err, &ahead) {
		return a.startSafeBoot(safeRecord, ahead.Error())
	}
	if errors.As(err, &unreadable) {
		return a.startSafeBoot(safeRecord, fmt.Sprintf("projection mirror could not be read before ledger replay: %v", unreadable))
	}
	var missing *store.MissingEventTargetError
	if errors.As(err, &missing) {
		return a.startSafeBoot(safeRecord, fmt.Sprintf("ledger replay found an invalid event reference: %v", missing))
	}

	if reason, ok := schemaRefusal(err, a.endsForRollback(cfg)); ok {
		logsink.Error("boot.refusal", "THE DATABASE HOLDS A SCHEMA THIS BINARY DOES NOT DECLARE — entering BOOT-SAFE (minimal, read-only): %v", err)
		return a.startSafeBoot(safeSchema, reason)
	}

	var refused *store.ReplayRefusedError
	if errors.As(err, &refused) && !a.endsForRollback(cfg) {
		logsink.Error("boot.refusal", "THE RECORD HOLDS AN ENTRY THIS BINARY DOES NOT TAKE — entering BOOT-SAFE (minimal, read-only): %v", err)
		return a.startSafeBoot(safeEntryRefused, fmt.Sprintf("record %d (%s): %v", refused.Seq, refused.Type, refused.Err))
	}

	var boundary *store.ReplayBoundaryError
	if errors.As(err, &boundary) && !a.endsForRollback(cfg) {
		logsink.Error("boot.refusal", "THE REPLAY DID NOT END AT THE VERIFIED RECORD — entering BOOT-SAFE (minimal, read-only): %v", err)
		return a.startSafeBoot(safeRecord, fmt.Sprintf("ledger replay did not end at the verified record: %v", boundary))
	}

	return stopped("prepare schema and replay", err)
}

func (a *App) sealRing0(s *liveStart) (done bool, err error) {
	birth := s.birth

	if a.rings == nil {
		a.rings = ring.NewManager()
	}

	if a.keyPair == nil {
		return true, fmt.Errorf("load Ring 0: no identity key to verify the constitution against")
	}

	rc, _, err := genesis.Ring0Of(birth, genesis.PinnedRoots())
	if err != nil {
		a.walkVerified = false
		if errors.Is(err, genesis.ErrRing0NotPlatforms) {
			return true, a.startSafeBoot(safeRecord, err.Error())
		}
		return true, a.startSafeBoot(safeRecord, fmt.Sprintf("the record's birth could not be loaded: %v", err))
	}
	if err := a.rings.SealConstitution(rc, a.keyPair.PublicKeyBytes()); err != nil {

		if !errors.Is(err, ring.ErrRing0Immutable) {
			a.walkVerified = false
		}
		return true, a.startSafeBoot(safeRecord, fmt.Sprintf("the Ring 0 constitution could not be installed: %v", err))
	}

	a.birth = a.verifiedName
	return false, nil
}

func (a *App) activateStore(s *liveStart) (done bool, err error) {
	cfg := s.cfg
	opened := s.opened
	owed := s.owed
	settle := s.settle

	st, err := a.activateDatabaseFormat(context.Background(), cfg, s.st)
	s.st = st
	if err != nil {
		return true, a.startSafeBoot(safeDatabaseFormat, err.Error())
	}
	a.store = st
	if st != opened {
		a.bootDropped = append(a.bootDropped, st.DroppedSuccessors()...)
	}
	st.SetWorkObserver(a.workObserved)
	st.SetOperatorASCII(cfg.Dashboard.OperatorASCII != nil && *cfg.Dashboard.OperatorASCII)
	st.SetOperatorVoices(cfg.Speech.OperatorSpeakers)
	a.settleNamedVoices(cfg.Speech.OperatorSpeakers)
	st.SetSelfModelMaxTokens(cfg.Prompt.SelfModelMaxTokens)
	st.SetRing2EvidenceChars(cfg.Prompt.Ring2EvidenceMaxChars)
	st.SetCharterMaxTokens(cfg.Prompt.CharterMaxTokens)
	st.SetToolResultRunes(cfg.Record.ToolResultRunes)

	settledBefore, stop, err := a.settleAndAskAboutRestore(st, cfg, s.kp, owed, settle, s.lg.Last())
	if stop {
		return true, err
	}
	s.settledBefore = settledBefore
	a.wakeMu.Lock()
	a.timeFac = cognitive.NewTIME(st, st)
	a.wakeMu.Unlock()
	a.timeFac.SetSafeSource(func() bool { _, s := a.SafeMode(); return s })
	if err := a.timeFac.DeleteLegacyAlarm("heartbeat", "retired mechanism: heartbeat is a goroutine ticker, not an alarm"); err != nil {
		return true, stopped("remove retired heartbeat alarm", err)
	}
	return false, nil
}

func (a *App) restoreRings(s *liveStart) (done bool, err error) {
	st := s.st

	snaps, err := st.RingSnapshots()
	if err != nil {
		return true, stopped("load ring snapshots", err)
	}

	restored := 0
	for _, sn := range snaps {
		if sn.RingLevel == int(ring.Ring3) && sn.Section == "operator" {
			removeOperatorModel(st, sn)
			continue
		}
		if err := a.rings.SetSection(ring.RingLevel(sn.RingLevel), sn.Section, sn.Content); err != nil {

			logsink.Error("ring.refusal", "ring snapshot %q at ring %d skipped: %v", sn.Section, sn.RingLevel, err)
			continue
		}
		restored++
	}
	if restored > 0 {
		logsink.Info("ring.start", "Ring snapshots restored: %d sections", restored)
	}
	brief, written, err := st.Brief()
	if err != nil {
		return true, stopped("load morning brief", err)
	}
	switch {
	case brief == "":
	case written.IsZero():

		logsink.Error("ring.refusal", "the stored morning brief's date cannot be read — the brief is not restored to the prompt; the next brief written replaces it")
	default:

		a.rings.RestoreBrief(brief, written)
	}

	a.loadRing5()
	return false, nil
}

func (a *App) resolveSubstrate(s *liveStart) (done bool, err error) {
	cfg := s.cfg
	lg := s.lg

	a.askWindowIfUndeclared(cfg.LLM)
	cc, llmEntry, err := a.resolveLLM()
	if err != nil {
		return true, stopped("LLM substrate", err)
	}

	a.sayContactLinesTheDoorRefuses(a.configSnapshot())

	a.sayConfigsSetAside(a.configSnapshot())
	if cc.APIKey == "" && cc.Credential == nil {

		logsink.Info("llm.refusal", "no API key on provider %q — expected for a local endpoint; if this provider requires one, chat will fail at call time with the provider's own error (set it in the dashboard, or %s)", llmEntry.Name, keyRemedy(llmEntry, cfg.LLM))
	}
	lg.SetModelID(cc.Model)

	a.adoptRuntime(llmEntry, nil)
	promptBudget := a.rememberPromptBudget(llmEntry, promptCeilingFor(cfg, llmEntry, cc.Model))
	_, budgetSrc := a.currentPromptBudget()

	a.llmClient = a.newLLMClient(cc, promptBudget)
	a.adoptRuntime(llmEntry, a.llmClient)
	a.llmSwap = newSwappableLLM(a.llmClient)

	a.failoverMovedCurrent(true)
	s.cc, s.llmEntry = cc, llmEntry
	s.promptBudget, s.budgetSrc = promptBudget, budgetSrc
	return false, nil
}

func (a *App) wireConversation(s *liveStart) (done bool, err error) {
	cfg := s.cfg
	st := s.st
	promptBudget := s.promptBudget
	budgetSrc := s.budgetSrc
	llmEntry := s.llmEntry
	toolReg, err := a.newToolRegistry(cfg)
	if err != nil {
		return true, err
	}
	a.toolReg = toolReg

	if names, aerr := st.AbandonUnfinishedToolCalls(); aerr != nil {
		logsink.Warn("boot.error", "could not reconcile in-flight tool record: %v", aerr)
	} else if len(names) > 0 {
		logsink.Warn("boot.refusal", "%d tool call(s) were in flight at last shutdown: %s — side effects unverified", len(names), strings.Join(names, ", "))
		a.bootInterrupted = names
	}

	a.safeTools = &safeToolRecord{}
	a.conv = conversation.New(a.llmSwap, appToolExecutor{a}, appToolDefiner{a},
		appTranscript{st: st, safe: a.safeTools}, appEmitter{a: a}, conversation.Config{

			MaxToolResultChars: toolResultCharsSetting.n(cfg),

			WrapUpAtCallLimit: true,

			ContextBudgetTokens: promptBudget,

			HistoryChunk: cfg.Prompt.RecentTurns / 2,

			ContextBudgetFallback: budgetSrc == budgetFallback,
			ThinkingBudget:        llmEntry.ThinkingBudget,

			PredictedThisTurn: a.predictedThisTurn,
			ReflectEvery:      a.reflectEvery,
			ReplaySafe:        replaySafeHook(toolReg),

			ThinkingKept: a.thinkingKept,

			ImagesRefused: a.imagesRefused,

			WallFact: a.wallFact,
		})

	a.conv.SetSteering(a)

	facilityBudget, facilitySource := a.currentFacilityBudget()
	a.promptGate = prompt.NewGate(appRingSource{rm: a.rings, priorities: a.store}, facilityBudget)
	a.promptGate.SetWindowKnown(facilitySource.window())
	a.composer = a.newComposer(promptBudget)
	a.composer.SetIdentitySource(st)

	a.setComposerName()

	a.composer.SetPluginOperations(pluginOperations(toolReg))
	a.composer.SetVoices(a.voicesForTurn)

	placed := a.applySubstrate(func() Config { return cfg })
	applyRoots(toolReg, cfg)
	if placed || len(cfg.Tools.ExtraRoots) > 0 {
		a.loadRing5()
	}
	s.toolReg = toolReg
	return false, nil
}

func (a *App) openDoor(s *liveStart) (done bool, err error) {
	cfg := s.cfg
	lg := s.lg
	kp := s.kp
	st := s.st
	door := &ledgerAdapter{Ledger: lg, kp: kp, st: st, onIntegrity: a.integrityLost, onAppend: a.ledgerAppended, held: a.heldSecrets}
	door.recoverSeal = func() error {

		heads, err := a.bootHeadVerifier(cfg)
		if err != nil {
			return fmt.Errorf("seal recovery witness proof unavailable: %w", err)
		}
		return lg.RecoverSeal(kp.PublicKeyBytes(), heads)
	}
	a.door = door

	a.keepWitnessEnvelope(kp, lg)
	s.door = door
	return false, nil
}

func (a *App) wireWitness(s *liveStart) (done bool, err error) {
	cfg := s.cfg
	lg := s.lg
	kp := s.kp
	door := s.door
	owed := s.owed
	settle := s.settle
	settledBefore := s.settledBefore

	witnessClient := witnessClientFor(cfg)
	a.witnessProbe = witnessClient
	a.successor = &successorDoor{keyPath: a.claimedKeyPath(cfg), st: a.store, held: func() bool { _, safe := a.SafeMode(); return safe }}
	anchorer := a.newWitnessAnchorer(cfg, witnessClient, lg, kp, door)

	anchorer.SetSealer(lg)

	anchorer.SetAppendPause(door)

	anchorer.SetFileGuard(door)

	anchorer.SetOnWitnessKeyKept(func(err error) {
		a.tellWitnessKeyKept(cfg.Witness.URL, err, witnessNoticeNow())
	})

	if cfg.Witness.URL != "" {
		anchorer.SetOnWitnessParked(func(err error) {
			a.tellWitnessParked(err, witnessNoticeNow())
		})
	}
	anchorer.SetOnIntegrityConflict(func(ce *witness.ConflictError) {

		if ce.WitnessSide {
			logsink.Error("witness.refusal", "the witness's row does not continue this record — NOT a reason for SAFE; the identity runs unwitnessed from here until the witness's side is put right: %v", ce)
			id := fmt.Sprintf("witness_row_%d", anchorer.LastAnchoredSeq())
			said := "The witness answered with a receipt this record cannot carry: its row for this identity no longer continues the record's witness heads. Nothing in its answer contradicts the record, which is intact, and the identity keeps running. Until whoever runs the witness puts that row right, new records are not witnessed and no segment is sealed. The detail: " + ce.Error()
			if _, err := a.store.AddOutboxNoticeOnce(id, "operator", "", said, nil); err != nil {
				logsink.Warn("witness.error", "the operator's notice that anchoring is off could not be written: %v", err)
			}
			return
		}

		logsink.Error("witness.refusal", "WITNESS INTEGRITY CONFLICT — entering SAFE MODE: %v", ce)
		a.enterSafeFor(witnessSafeTrigger(ce), fmt.Sprintf("witness rollback/fork conflict: %v", ce))
	})

	anchorer.SetOnUnrecognisedConflict(func(ce *witness.ConflictError) {
		a.tellUnrecognisedWitnessReply(cfg.Witness.URL, ce, witnessNoticeNow())
	})

	anchorer.SetOnStandingRefusal(func(ce *witness.ConflictError, why string) {
		a.tellWitnessRefusalStands(cfg.Witness.URL, ce, why, witnessNoticeNow())
	})
	anchorer.SetOnEnrolmentAdopted(func(registeredID string) {
		a.tellWitnessEnrolmentAdopted(cfg.Witness.URL, registeredID, witnessNoticeNow())
	})
	if cfg.Witness.URL != "" {
		a.anchorer = anchorer
	}

	if _, safe := a.SafeMode(); !safe {
		if err := anchorer.SettlePending(); errors.Is(err, witness.ErrWitnessOperationActive) {
			logsink.Warn("witness.refusal", "the witness receipt pending beside the ledger was not settled at boot: witness work is parked behind an operation this version cannot carry out: %v", err)
		} else if errors.Is(err, witness.ErrPendingReceiptRefused) {
			logsink.Error("witness.refusal", "the witness receipt pending beside the ledger was refused at boot — anchoring is refused until it is settled: %v", err)
		} else if err != nil {
			logsink.Error("witness.error", "the witness receipt pending beside the ledger was not settled at boot — the next anchor pass tries again first: %v", err)
		}
	}
	a.assertRestoresAtStart(cfg, door, owed, settle, settledBefore)
	s.anchorer = anchorer
	return false, nil
}

func (a *App) activatePlugins(s *liveStart) (done bool, err error) {
	cfg := s.cfg
	st := s.st
	toolReg := s.toolReg
	door := s.door

	pluginOpts, err := a.buildPluginOptions(st, toolReg, door)
	if err != nil {

		logsink.Error("plugins.refusal", "broker/trust-root config REFUSED, all plugins run quarantined: %v", err)
		pluginOpts = nil
	}

	a.sections = sections.NewRegistry()
	for _, sec := range dashboard.BuiltInSections() {
		_ = a.sections.Register(sec)
	}
	a.sections.SetSafeSource(a.SafeMode)

	a.startPluginSubsystem(toolReg, pluginOpts)

	if ds := cfg.Plugins.DevSection; ds != nil {
		if reason, safe := a.SafeMode(); safe {
			logsink.Warn("dev.refusal", "dev section %q: REFUSED — runtime is in SAFE mode (%s); unverified bytes stay off the screen", ds.ID, reason)
		} else if sec, derr := sections.ActivateDev(ds.ID, ds.Path); derr != nil {
			logsink.Warn("dev.refusal", "dev section %q: REFUSED, skipped: %v", ds.ID, derr)
		} else if rerr := a.sections.Register(sec); rerr != nil {
			logsink.Warn("dev.refusal", "dev section %q: registration REFUSED: %v", ds.ID, rerr)
		} else {
			a.pluginMu.Lock()
			a.sectionActs = append(a.sectionActs, sec)
			a.pluginMu.Unlock()
			logsink.Warn("dev.decision", "dev section %q serving UNVERIFIED from %s (banner on, cache off, SAFE refuses)", ds.ID, ds.Path)
		}
	}
	return false, nil
}

func (a *App) wireEngine(s *liveStart) (done bool, err error) {
	cfg := s.cfg
	st := s.st
	door := s.door
	toolReg := s.toolReg

	a.executor = cognitive.NewExecutor(st)
	a.executor.SetHolds(a.fg)
	a.executor.SetWorkers(cfg.Agency.QueueWorkers)
	a.executor.SetQuiesceGate(a.gate)
	a.executor.RegisterHandler(&alarmHandler{time: a.timeFac})
	a.executor.RegisterHandler(&timerWakeHandler{a: a})

	a.store.SetClaimLimit(identity.TimerWakeWorkKind, 1)
	a.executor.RegisterHandler(&subagentHandler{a: a})
	a.queueWake = a.executor.Wake

	a.wireProjects(cfg)
	a.adoptEngine(identity.NewEngine(st, door, a.rings, toolDiscovererAdapter{toolReg}, identity.Ports{
		Projects:     projectsAdapter{a},
		Voice:        voiceModeAdapter{a},
		HeardHistory: a.recallHeard,
		WorkState:    a.readWorkState,
		Continuity:   a.continuity.Port(),
		Timers:       appTimers{time: a.timeFac, read: identity.NewStoreTimers(st)},
		Embedder:     sourceEmbedder{a},

		ConversationWindow: cfg.Memory.ConversationVectorWindow,
		ToolResultChars:    cfg.Prompt.MaxToolResultChars,
		AlarmFirings:       a.alarmFirings,
		WorkLineMaxChars:   a.workLineMaxChars,
		StandingMaxChars:   a.standingMaxChars,
		Reachable:          func(name string) bool { return len(a.reachFor(name)) > 0 },
		AskProposer:        a.proposeAsk,
		VoiceAsker:         a.proposeVoiceAsk,
		AskFits:            a.askFits,
		WorkStarted:        a.workStarted,
		WorkDelivered:      a.workDelivered,
		ConfirmSpokenWord:  a.confirmSpokenWord,
		WorkWake:           a.executor.Wake,
		YieldGate:          a.yieldGate,
		CeilingGate:        a.pastCeiling,
		RouteLimits:        a.spawnLimitsFor,
	}))
	a.applyAgency(cfg)

	if p, why := a.activeOpenProject(); p == nil && why != "" {
		logsink.Info("project.decision", "restored project focus dropped — %s", why)
		if err := a.store.SetActiveProject(""); err != nil {
			logsink.Error("project.error", "the dropped focus could not be cleared, and the next start meets it again: %v", err)
		}
	}

	a.timeFac.SetFireObserver(func(owner, alarmID string, accepted bool) {
		a.emitPluginEvent(pluginhost.TopicAlarmFired, map[string]any{"owner": owner, "alarm_id": alarmID, "accepted": accepted})
	})
	a.timeFac.RegisterOwner(a.continuity.AlarmOwner())
	a.timeFac.RegisterOwner(a.pn.AlarmOwner())
	a.timeFac.RegisterOwner(memoryOwner{a})
	a.timeFac.RegisterOwner(scheduleOwner{})

	timerOwner := identity.NewTimerDeliveryOwner(a.engine)

	if r, ok, err := st.LastRestore(); err != nil {
		logsink.Warn("restore.error", "%v — an alarm due before it fires without saying it may already have been delivered", err)
	} else if ok {
		timerOwner.RestoredMs = r.At.UnixMilli()
	}
	timerOwner.OnSafeWake = a.drainSafeWakes
	a.timerOwner = timerOwner
	a.timeFac.RegisterOwner(timerOwner)

	toolReg.ObserveFetches(a.engine.NoteExternalFetch)
	return false, nil
}

func (a *App) settleBootState(_ *liveStart) (done bool, err error) {

	if reason, safe := a.SafeMode(); safe {
		a.applySafeState(reason)
	}
	a.tellTheOperatorHowItRuns()

	a.sweepBootWork()
	a.promiseConditionsAtBoot()
	return false, nil
}

func (a *App) buildUpdateChecker(s *liveStart) (done bool, err error) {
	cfg := s.cfg

	a.updateChecker = updates.NewChecker(
		a.platformReleaseRoot,
		func() string { return Current() },
		func() bool { return a.configSnapshot().Updates.Automatic },
		func() string { return a.configSnapshot().Updates.Repo },
		a.gate,
		filepath.Dir(a.claimedLedgerPath(cfg)),
		func() bool { _, s := a.SafeMode(); return s },
		func() bool { return packagefmt.HostTopology() == "mobile_app_host" },
	)

	a.updateChecker.SetPlatformTrust(a.platformReleaseTrust)

	a.updateChecker.SetRunner(a.runBackground)

	a.updateChecker.SetTrustLists(a.bringTrustLists)

	a.updateChecker.SetStranded(a.strandedBy)

	a.updateChecker.SetInterval(a.updateInterval)

	a.updateChecker.SetAPIURL(func() string { return a.configSnapshot().Updates.APIURL })

	a.updateChecker.SetTrustSet(func() *packagefmt.RevocationStatusSet {
		if opts := a.pluginOptions(); opts != nil {
			return opts.Roots.Revocation
		}
		return nil
	})
	return false, nil
}

func (a *App) startLiveDashboard(s *liveStart) (done bool, err error) {
	cfg := s.cfg
	lg := s.lg

	collectAbandonedDownloads()
	startDashboard := a.dashboard == nil
	if startDashboard {
		d, derr := a.newDashboard(a.buildLiveHandler())
		if derr != nil {
			return true, fmt.Errorf("dashboard credentials: %w", derr)
		}
		a.dashboard = d
		a.dashboard.SetQuiesceGate(a.gate)
	}

	if s.releasePendingBroadcast == nil {
		s.releasePendingBroadcast = a.holdPendingConfigBroadcast()
	}

	if cfg.Tools.SandboxOff {
		a.applySavedSandbox(cfg)
		a.loadRing5()
	}
	a.dashboard.SetWebhookHandler(a.handleWebhook)

	a.projectsPush = func(id string, ws *dashboard.WorkspaceState) {
		a.dashboard.PushWorkspace(id, ws)
	}
	a.projectsListPush = a.dashboard.BroadcastProjects
	a.wireVoiceSinks()
	if startDashboard {
		_, err := a.dashboard.Start(tlsDirFor(cfg))
		if err != nil {
			return true, fmt.Errorf("dashboard start: %w", err)
		}
		fmt.Printf("AII OS — %s\n", a.resolveDisplayName())
		a.printDashboardURLs()
		fmt.Printf("Ledger seq: %d\n", lg.LastSeq())
	}

	a.dashboard.SetSections(a.sections)
	a.dashboard.SetLayoutSource(a.currentUILayout)
	a.loadUILayout(false)
	a.dashboard.SetThemeSource(a.currentUITheme)
	a.loadUITheme(false)

	a.dashboard.SetUIOverlay(a.uiOverlayDir())

	a.dashboard.SetApprovedScripts(a.configSnapshot().Dashboard.ApprovedScripts)

	a.seedOverlayREADME()

	a.dashboard.SetBuildStamp(BuildIdentity())

	a.store.OnOutboxWrite(a.dashboard.PokeOutbox)

	a.store.OnOutboxWrite(a.pokeOutboxForNotices)
	a.wireInteractionView()
	return false, nil
}

func (a *App) wireCognition(s *liveStart) (done bool, err error) {
	cfg := s.cfg
	anchorer := s.anchorer
	door := s.door

	bgCtx := a.bgCtx
	a.warnTempHome(cfg.Identity.LedgerPath)
	a.snapshotUILayoutPath(cfg.Identity.LedgerPath)

	a.timeFac.SetAlarmEnqueuer(alarmEnqueuerAdapter{ex: a.executor})

	a.installPlatformWake()
	if err := a.wireCognitive(bgCtx, anchorer, door, cfg); err != nil {
		return true, err
	}
	s.bgCtx = bgCtx
	return false, nil
}

func (a *App) startBackgroundOwners(s *liveStart) (done bool, err error) {
	cfg := s.cfg
	bgCtx := s.bgCtx
	llmEntry := s.llmEntry
	cc := s.cc

	a.settleInterruptedSends()
	a.executor.Start(bgCtx)

	a.releaseHeldPromise(releasedAtRestart)

	a.startMachineLink(bgCtx, cfg)
	a.startPluginSweep(bgCtx)
	a.runBackground(func() { a.catalog.Run(bgCtx, a.catalogRefreshed, a.catalogRefreshEvery) })
	a.runBackground(func() { a.runOutbox(bgCtx) })
	a.startSelectedModalities(llmEntry, cc.Model)

	return false, nil
}

func (a *App) goLiveAndWatch(s *liveStart) (done bool, err error) {
	cfg := s.cfg
	a.goLive(cfg)

	if s.holdUntilSwap {
		a.wirePublicName(cfg)
	} else {
		a.wirePublicNameAndRelease(cfg, s.releasePendingBroadcast)
	}

	if a.dashboard != nil {
		a.startDashboardPublicName(startNameStep)
	}
	a.runBackground(func() { a.watchConfig(cfg.SourcePath) })
	a.runBackground(a.watchUILayout)
	a.runBackground(a.watchUITheme)
	a.runBackground(a.watchUIOverlay)
	a.runBackground(a.watchProjects)
	a.installReloadSignal()
	return false, nil
}

func (a *App) markBootHealthy(s *liveStart) (done bool, err error) {
	cfg := s.cfg
	bgCtx := s.bgCtx

	updates.WriteBootMarker(filepath.Dir(a.claimedLedgerPath(cfg)))
	a.dropSettledConfigCopies(cfg.SourcePath)

	a.runBackground(func() {
		a.updateChecker.Run(bgCtx)
	})

	a.runBackground(func() { a.putBackCarriedAtStart(bgCtx) })

	for _, line := range a.toolReg.ShellKeptFileLines() {
		logsink.Warn("shell.refusal", "%s", line)
	}

	a.executor.Wake()
	return false, nil
}

func (a *App) sweepBootWork() {
	if reclaimed, err := a.store.SweepAbandonedClaims(time.Now().UTC().UnixMilli()); err != nil {
		logsink.Warn("workq.error", "boot abandoned-claim sweep failed: %v", err)
	} else if reclaimed > 0 {
		logsink.Info("workq.decision", "reclaimed %d abandoned work claim(s) from a prior process at boot", reclaimed)
	}
	if swept, err := a.store.SweepOrphanWorkSessions(); err != nil {
		logsink.Warn("work.error", "orphan sweep failed: %v", err)
	} else if len(swept) > 0 {
		logsink.Info("work.decision", "closed %d work session(s) orphaned by a previous shutdown", len(swept))
		a.bootSwept = swept
	}
}

func (a *App) openVerifiedRecord(cfg Config, kp *crypto.KeyPair) (*ledger.Ledger, *ledger.Event, error) {

	heads, err := a.bootHeadVerifier(cfg)
	if err != nil {
		logsink.Error("boot.refusal", "BESIDE THE LEDGER DO NOT VERIFY — entering BOOT-SAFE (minimal, read-only): %v", err)
		return nil, nil, a.startSafeBoot(safeRecord, fmt.Sprintf("witness keys beside the ledger do not verify: %v", err))
	}

	var tail *witness.LocalTail
	var tailErr error
	var tailCheck *witness.TailCheck
	var birth *ledger.Event
	var nameScan ledger.IdentityNameScanner

	ledgerPath := a.claimedLedgerPath(cfg)
	lg, verified, err := ledger.OpenVerified(ledgerPath, kp.PublicKeyBytes(), heads, func(evt *ledger.Event) error {
		if tailCheck == nil {
			tail, tailErr = witness.ReadLocalTail(filepath.Dir(ledgerPath))
			tailCheck = witness.NewTailCheck(tail)
		}
		if birth == nil && evt.Type == ledger.EventRing0Genesis {
			birth = genesis.CopyEvent(evt)
		}
		nameScan.Feed(evt.Type, evt.Payload)
		return tailCheck.Visit(evt)
	}, func(through uint64) error {
		if tailErr == nil {
			tailErr = tailCheck.Held()
		}
		if tailErr != nil {
			return tailErr
		}
		return store.CheckAcknowledgedPrefix(a.claimedDBPath(cfg), through)
	})
	if err != nil {

		var pathErr *os.PathError
		var systemErr syscall.Errno
		if errors.As(err, &pathErr) || errors.As(err, &systemErr) || errors.Is(err, ledger.ErrLedgerInUse) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, nil, stopped("open verified ledger", err)
		}
		var ahead *store.MirrorAheadError
		var unreadable *store.MirrorReadError
		if errors.As(err, &ahead) {
			return nil, nil, a.startSafeBoot(safeRecord, ahead.Error())
		}
		if errors.As(err, &unreadable) {
			return nil, nil, a.startSafeBoot(safeRecord, fmt.Sprintf("projection mirror could not be read before ledger replay: %v", unreadable))
		}
		var verification *ledger.VerifyFailure
		if tailErr != nil && !errors.As(err, &verification) {
			return nil, nil, a.startSafeBoot(safeRecord, fmt.Sprintf("witness-tail check failed at startup: %v", tailErr))
		}
		if errors.Is(err, ledger.ErrRecordUnreadable) {
			return nil, nil, a.startSafeBoot(safeRecord, fmt.Sprintf("the ledger could not be read at startup: %v", err))
		}
		if !errors.As(err, &verification) && !errors.Is(err, ledger.ErrRecordUnreadable) && !errors.Is(err, ledger.ErrTailConflict) && !errors.Is(err, ledger.ErrSegmentSet) {
			return nil, nil, stopped("open verified ledger", err)
		}

		logsink.Error("boot.refusal", "LEDGER CHAIN VERIFICATION FAILED — entering BOOT-SAFE (minimal, read-only): %v; witness: %s", err, heads.Summary())
		return nil, nil, a.startSafeBoot(safeRecord, fmt.Sprintf("chain verification failed at startup: %v; witness: %s", err, heads.Summary()))
	}

	a.ledger = lg
	a.walkVerified = true
	if heads.Unverified() > 0 {
		logsink.Warn("boot.refusal", "%d witness heads in the tail carry receipts under keys not persisted beside the ledger — accepted on the identity's proof; they will not seal", heads.Unverified())
	}

	a.bootChain = fmt.Sprintf("verified at boot through record %d", verified)
	a.bootAttested = -1
	if seq, hash, ok := heads.Attested(); ok {
		a.bootAttested, a.bootAttestedHash = int64(seq), hash
		a.bootChain += fmt.Sprintf("; witnessed through record %d", seq)
	} else {
		a.bootChain += "; no record witnessed"
	}
	if tail != nil {
		a.bootChain += fmt.Sprintf("; holds record %d, the last the witness's tail names", tail.LedgerOrdinal)
	}
	a.verifiedName = birthReadFromScanner(&nameScan)
	return lg, birth, nil
}

func (a *App) warnTempHome(ledgerPath string) {
	home := filepath.Dir(ledgerPath)
	abs, err := filepath.Abs(home)
	if err != nil {
		abs = home
	}
	slash := filepath.ToSlash(abs)
	tmp := filepath.ToSlash(os.TempDir())
	if strings.HasPrefix(slash, tmp+"/") || slash == tmp || strings.HasPrefix(slash, "/tmp/") {
		logsink.Warn("boot.refusal", "the identity's home (%s) is under a TEMPORARY directory — temp directories are cleaned by the OS and by habit, so move the data dir to durable storage unless this identity is deliberately disposable", abs)
	}
}

func replaySafeHook(reg *tools.Registry) func(llm.ToolCall) bool {
	if reg == nil {
		return nil
	}
	return func(tc llm.ToolCall) bool { return reg.ReplaySafe(routedCall(reg, tc).Function.Name) }
}

func (a *App) bootHeadVerifier(cfg Config) (*witness.HeadVerifier, error) {
	return a.headVerifierFor(cfg, filepath.Dir(a.claimedLedgerPath(cfg)))
}

func (a *App) headVerifierFor(cfg Config, ledgerDir string) (*witness.HeadVerifier, error) {
	platform, err := witnessPlatform(cfg)
	if err != nil {
		return nil, err
	}
	return witness.LoadHeadVerifier(ledgerDir, platform)
}

func witnessPlatform(cfg Config) (*witness.PublicKeyEnvelope, error) {
	return witness.LoadPlatformEnvelope(cfg.Witness.PlatformPubkeyPath)
}

func removeOperatorModel(st *store.Store, sn store.RingSnapshot) {
	if err := st.RemoveRingSection(sn.RingLevel, sn.Section); err != nil {
		logsink.Warn("ring.error", "Ring 3's operator model is no longer shown, and could not be removed from the store (%v); the next start tries again", err)
		return
	}
	logsink.Info("ring.start", "Ring 3's operator model (%d characters, written %s) is removed: what the identity learns about the operator is recorded as beliefs with evidence now, and \"Who You Work With\" is rendered from them after the charter. It read: %s",
		utf8.RuneCountInString(sn.Content), sn.UpdatedAt, sn.Content)
}

func (a *App) newComposer(promptBudget int) *prompt.Composer {
	c := prompt.New(a.rings, promptBudget)
	c.SetClosing(conversation.SystemAdditions())

	c.SetChosenName(func() string {
		name, _ := a.uiNameFromFile()
		return name
	})
	c.SetOperatorBound(a.operatorBeliefsMaxChars)
	c.SetSafeClosing(conversation.SystemAdditionsSaying(prompt.SafeClosing))
	return c
}

func (a *App) holdPendingConfigBroadcast() func(broadcast bool) {
	a.dashboard.HoldPendingConfigBroadcast()
	released := false
	return func(broadcast bool) {
		if released || a.dashboard == nil {
			return
		}
		released = true
		if broadcast {
			a.dashboard.ReleasePendingConfigBroadcast(true)
			return
		}
		a.dashboard.DiscardPendingConfigBroadcast()
	}
}

func (a *App) wirePublicName(cfg Config) {
	if a.beforePublicNameWire != nil {
		a.beforePublicNameWire()
	}
	if err := a.pn.Wire(publicNameSettingsOf(cfg)); err != nil {
		logsink.Warn("route.refusal", "%v — the dashboard serves the local certificate until this is fixed", err)
	}
}

func (a *App) wirePublicNameAndRelease(cfg Config, release func(bool)) {
	a.wirePublicName(cfg)
	release(true)
}

func (a *App) startDashboardPublicName(startNameStep func()) {
	runPublicName := func() {
		settings := publicNameSettingsOf(a.configSnapshot())

		settings.Host = a.dashboard.BindHost()
		settings.TLS = a.dashboard.Scheme() == "https"
		a.pn.LearnServiceZone()
		a.pn.AutoClaim(settings)

		a.pn.Signal()
		for _, line := range a.pn.Advice(settings, a.dashboard.TLSMaterial()) {

			fmt.Println(line)
		}
	}
	if a.dashboard.WasPendingBind() {

		a.dashboard.OnNetworkBound(func(string) {
			a.runBackground(func() {
				defer startNameStep()
				runPublicName()
				a.dashboard.BroadcastPendingConfig()
			})
		})
		return
	}
	a.runBackground(func() {
		defer startNameStep()
		runPublicName()
	})
}
