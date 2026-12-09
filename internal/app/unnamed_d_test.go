package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func unnamedDAppEnv(name string, turn uint64, excerpt string) map[string]any {
	return map[string]any{
		"schema":  "aii.identity_name.v1",
		"name":    name,
		"turn":    turn,
		"excerpt": excerpt,
		"basis":   "conversation_turn",
	}
}

func startLiveWithCleanup(t *testing.T, a *App) error {
	t.Helper()
	if err := startLiveForTest(a); err != nil {
		return err
	}
	t.Cleanup(func() { stopApp(t, a) })
	return nil
}

func unnamedDAppendSigned(t *testing.T, keyPath, ledgerPath string, typ ledger.EventType, ring int, payload any) {
	t.Helper()
	kp, err := crypto.LoadKeyPair(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	lg, err := ledger.New(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	defer lg.Close()
	if _, err := lg.Append(typ, ring, payload, kp); err != nil {
		t.Fatal(err)
	}
}

func writeAppUIName(t *testing.T, a *App, name string) string {
	t.Helper()
	p := filepath.Join(a.uiOverlayDir(), uiNameFileName)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestUnnamedDLiveNaming1AImmediateAndAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	keyPath, ledgerPath, dbPath := birthFixture(t, dir, "Unnamed")
	cfg := safebootConfig(t, dir, "Unnamed", keyPath, ledgerPath, dbPath)

	a := New(cfg)
	if err := startLiveWithCleanup(t, a); err != nil {
		t.Fatalf("first start: %v", err)
	}

	if st, err := a.buildLiveHandler().GetStats(); err != nil || !st.Born || st.Name != "" || st.NameUnread {
		t.Fatalf("initial status: %+v %v; want born, empty, read", st, err)
	}
	p0, err := a.composer.Compose("", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p0.Text, "Your record holds no name.") {
		t.Fatalf("unnamed baseline opening missing no-name line: %.200q", p0.Text)
	}

	if err := a.engine.RecordConversationTurn("operator", "Yes, I approve rel_operator_01 charter."); err != nil {
		t.Fatal(err)
	}
	charterWord, err := a.store.LatestOperatorWord()
	if err != nil || charterWord == nil {
		t.Fatalf("charter word: %v %v", charterWord, err)
	}
	if _, err := a.engine.ExecuteAction(context.Background(), "verb", "commit", map[string]any{
		"variant":           "relationship.upsert",
		"id":                "rel_operator_01",
		"supersedes":        "rel_fixture",
		"counterpart_name":  "Elena",
		"counterpart_role":  "operator",
		"trust_level":       "deep",
		"autonomy_level":    "trusted",
		"relationship_type": "operator",
		"charter_text":      "Our active charter.",
	}); err != nil {
		t.Fatalf("establish active operator relationship: %v", err)
	}

	if err := a.engine.RecordConversationTurn("operator", "Yes, Taylor suits you."); err != nil {
		t.Fatal(err)
	}
	if _, err := a.engine.ExecuteAction(context.Background(), "verb", "commit", map[string]any{
		"variant":       "relationship.upsert",
		"id":            "rel_operator_01",
		"identity_name": "Taylor",
	}); err != nil {
		t.Fatalf("live 2B naming commit: %v", err)
	}

	if got, unread := a.displayName(); got != "Taylor" || unread {
		t.Errorf("immediate displayName: (%q, unread=%v), want (\"Taylor\", false)", got, unread)
	}
	if st, err := a.buildLiveHandler().GetStats(); err != nil || st.Name != "Taylor" || st.NameUnread {
		t.Errorf("immediate status: %+v %v; want Taylor, read", st, err)
	}
	p1, err := a.composer.Compose("", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(p1.Text, "You are Taylor.\n\n") {
		t.Errorf("immediate composer opening did not update to Taylor: %.120q", p1.Text)
	}
	stopApp(t, a)

	a2 := New(cfg)
	if err := startLiveWithCleanup(t, a2); err != nil {
		t.Fatalf("restart: %v", err)
	}
	if a2.birth != (birthRead{name: "Taylor", read: true}) {
		t.Errorf("restart a.birth = %+v, want {name:Taylor read:true}", a2.birth)
	}
	if got, ok := a2.store.IdentityName(); !ok || got != "Taylor" {
		t.Errorf("restart Store.IdentityName = (%q, %v), want (\"Taylor\", true)", got, ok)
	}
	if st, err := a2.buildLiveHandler().GetStats(); err != nil || st.Name != "Taylor" || st.NameUnread {
		t.Errorf("restart status: %+v %v; want Taylor, read", st, err)
	}
	p2, err := a2.composer.Compose("", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(p2.Text, "You are Taylor.\n\n") {
		t.Errorf("restart composer opening: %.120q", p2.Text)
	}
	rel, err := a2.store.CurrentOperatorRelationship()
	if err != nil || rel == nil {
		t.Fatalf("restart rel: %v %v", rel, err)
	}
	ca, err := a2.store.CharterApproval(rel)
	if err != nil || ca.Turn != charterWord.TurnSeq || ca.Excerpt != charterWord.Content {
		t.Errorf("2B naming displaced CharterApproval across restart: got %+v (err=%v), want turn=%d excerpt=%q", ca, err, charterWord.TurnSeq, charterWord.Content)
	}

	if err := a2.engine.RecordConversationTurn("operator", "Yes, Sable now."); err != nil {
		t.Fatal(err)
	}
	if _, err := a2.engine.ExecuteAction(context.Background(), "verb", "commit", map[string]any{
		"variant":       "relationship.upsert",
		"id":            "rel_operator_01",
		"identity_name": "Sable",
	}); err != nil {
		t.Fatalf("4A rename commit: %v", err)
	}
	if got := a2.resolveDisplayName(); got != "Sable" {
		t.Errorf("immediate 4A rename displayName = %q, want Sable", got)
	}
	stopApp(t, a2)

	a3 := New(cfg)
	if err := startLiveWithCleanup(t, a3); err != nil {
		t.Fatalf("restart after 4A rename: %v", err)
	}
	if got, unread := a3.displayName(); got != "Sable" || unread {
		t.Errorf("restart after 4A rename: (%q, unread=%v), want (\"Sable\", false)", got, unread)
	}
}

func TestUnnamedDThreeReadersCitationConflictSuccessionAndNoNameVsUnread(t *testing.T) {
	runCase := func(t *testing.T, birth string, ops []map[string]any, withFile string, wantName string, wantRead bool) {
		t.Helper()
		dir := t.TempDir()
		keyPath, ledgerPath, dbPath := birthFixture(t, dir, birth)
		for _, op := range ops {
			unnamedDAppendSigned(t, keyPath, ledgerPath, ledger.EventRelationshipUpsert, 1, op)
		}
		cfg := safebootConfig(t, dir, birth, keyPath, ledgerPath, dbPath)
		a := New(cfg)
		if withFile != "" {
			a.snapshotUILayoutPath(ledgerPath)
			writeAppUIName(t, a, withFile)
		}
		if err := startLiveWithCleanup(t, a); err != nil {
			t.Fatalf("startLive: %v", err)
		}

		if got, ok := a.store.IdentityName(); got != wantName || ok != wantRead {
			t.Errorf("Store.IdentityName = (%q, %v), want (%q, %v)", got, ok, wantName, wantRead)
		}

		wantShown := wantName
		if wantRead && wantName == "" && withFile != "" {
			wantShown = withFile
		}
		if got, unread := a.displayName(); got != wantShown || unread != !wantRead {
			t.Errorf("boot displayName = (%q, unread=%v), want (%q, unread=%v)", got, unread, wantShown, !wantRead)
		}
		if st, err := a.buildLiveHandler().GetStats(); err != nil || st.Name != wantShown || st.NameUnread != !wantRead {
			t.Errorf("boot GetStats = (name=%q unread=%v err=%v), want (name=%q unread=%v)", st.Name, st.NameUnread, err, wantShown, !wantRead)
		}
		p, err := a.composer.Compose("", 0)
		if err != nil {
			t.Fatalf("compose: %v", err)
		}
		switch {
		case !wantRead:
			if strings.Contains(p.Text, "Your record holds no name.") {
				t.Errorf("Control B (unread) must NEVER say 'Your record holds no name.': %.200q", p.Text)
			}
			if withFile != "" && strings.Contains(p.Text, "You are "+withFile) {
				t.Errorf("Control B (unread) leaked file name into 'You are': %.200q", p.Text)
			}
		case wantName == "":
			if !strings.Contains(p.Text, "Your record holds no name.") {
				t.Errorf("Control A (no name) must say 'Your record holds no name.': %.200q", p.Text)
			}
		default:
			if !strings.HasPrefix(p.Text, "You are "+wantName+".\n\n") {
				t.Errorf("verified named opening = %.120q, want prefix 'You are %s.'", p.Text, wantName)
			}
		}

		slot, err := install.Create(t.TempDir(), 0)
		if err != nil {
			t.Fatal(err)
		}
		if withFile != "" {
			fp := filepath.Join(slot, "data", "ui", "name")
			if err := os.MkdirAll(filepath.Dir(fp), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(fp, []byte(withFile+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		b := install.BornAt(slot, ledgerPath)
		wantState := install.BornNoName
		switch {
		case !wantRead:
			wantState = install.CouldNotTell
		case wantName != "":
			wantState = install.BornNamed
		}
		if b.State != wantState || b.Name != wantShown {
			t.Errorf("install.BornAt = %+v, want state=%v name=%q", b, wantState, wantShown)
		}
	}

	op := func(id, supersedes, charter string, turn uint64, excerpt string, env any) map[string]any {
		m := map[string]any{
			"id":                        id,
			"counterpart_name":          "Operator",
			"counterpart_role":          "operator",
			"relationship_type":         "founding_operator",
			"operator_approval_excerpt": excerpt,
			"operator_approval_turn":    turn,
			"approval_basis":            "conversation_turn",
		}
		if supersedes != "" {
			m["supersedes"] = supersedes
		}
		if charter != "" {
			m["charter_text"] = charter
		}
		if env != nil {
			m["identity_name_record"] = env
		}
		return m
	}

	t.Run("matching citation agrees across all 3 readers", func(t *testing.T) {
		runCase(t, "Unnamed", []map[string]any{
			op("rel_fixture", "", "", 7, "Yes, Taylor.", unnamedDAppEnv("Taylor", 7, "Yes, Taylor.")),
		}, "FileFallback", "Taylor", true)
	})

	t.Run("conflicting turn is unread across all 3 readers (Control B)", func(t *testing.T) {
		runCase(t, "Mira", []map[string]any{
			op("rel_fixture", "", "", 7, "Yes, Taylor.", unnamedDAppEnv("Taylor", 8, "Yes, Taylor.")),
		}, "FileFallback", "", false)
	})

	t.Run("conflicting excerpt is unread across all 3 readers (Control B)", func(t *testing.T) {
		runCase(t, "Mira", []map[string]any{
			op("rel_fixture", "", "", 7, "Yes, Taylor.", unnamedDAppEnv("Taylor", 7, "Different words.")),
		}, "FileFallback", "", false)
	})

	t.Run("malformed earlier v1 then valid later v1 is unread across all 3 readers", func(t *testing.T) {
		runCase(t, "Mira", []map[string]any{
			op("rel_fixture", "", "", 7, "Bad.", unnamedDAppEnv("Unnamed", 7, "Bad.")),
			op("rel_fixture", "", "", 8, "Taylor.", unnamedDAppEnv("Taylor", 8, "Taylor.")),
		}, "FileFallback", "", false)
	})

	peer := func(id string, turn uint64, excerpt string, env any) map[string]any {
		m := map[string]any{
			"id":                        id,
			"counterpart_name":          "Casey",
			"counterpart_role":          "peer",
			"relationship_type":         "peer",
			"operator_approval_excerpt": excerpt,
			"operator_approval_turn":    turn,
			"approval_basis":            "conversation_turn",
		}
		if env != nil {
			m["identity_name_record"] = env
		}
		return m
	}

	checkHistoricalFormerFork := func(t *testing.T, ops []map[string]any, wantName string) {
		t.Helper()
		dir := t.TempDir()
		keyPath, ledgerPath, dbPath := birthFixture(t, dir, "Unnamed")
		for _, evOp := range ops {
			unnamedDAppendSigned(t, keyPath, ledgerPath, ledger.EventRelationshipUpsert, 1, evOp)
		}

		st, err := store.NewForTest(filepath.Join(t.TempDir(), "mirror.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		evts, err := ledger.ReadAll(ledgerPath)
		if err != nil {
			t.Fatalf("read signed ledger: %v", err)
		}
		for _, ev := range evts {
			if _, err := st.DB().Exec(
				`INSERT INTO ledger (seq, prev, ts, type, ring, payload, content) VALUES (?, ?, ?, ?, ?, ?, '')`,
				ev.Seq, ev.Prev, ev.Timestamp, string(ev.Type), ev.Ring, string(ev.Payload),
			); err != nil {
				t.Fatalf("seed ledger mirror seq %d: %v", ev.Seq, err)
			}
		}
		if got, ok := st.IdentityName(); !ok || got != wantName {
			t.Errorf("Store.IdentityName (former-operator fork mirror) = (%q, %v), want (%q, true)", got, ok, wantName)
		}

		cfg := safebootConfig(t, dir, "Unnamed", keyPath, ledgerPath, dbPath)
		a := New(cfg)
		if err := startLiveWithCleanup(t, a); err != nil {
			t.Fatalf("startLive (former-operator fork): %v", err)
		}
		reason, safe := a.SafeMode()
		if !safe {
			t.Errorf("boot stayed live on superseded rel_fixture fork; want SAFE entry refusal")
		} else if !strings.Contains(reason, "relationship.upsert") ||
			!strings.Contains(reason, "rel_fixture") ||
			!strings.Contains(reason, "must supersede the current one") {
			t.Errorf("boot entered SAFE for unexpected reason %q; want rel_fixture Ring 1 fork refusal", reason)
		}
		if gotDisp, unread := a.displayName(); gotDisp != "" || !unread {
			t.Errorf("SAFE boot displayName = (%q, unread=%v), want (\"\", true)", gotDisp, unread)
		}

		slot, err := install.Create(t.TempDir(), 0)
		if err != nil {
			t.Fatal(err)
		}
		b := install.BornAt(slot, ledgerPath)
		if b.State != install.BornNamed || b.Name != wantName {
			t.Errorf("install.BornAt (former-operator fork) = %+v, want BornNamed %q", b, wantName)
		}
	}

	t.Run("succession former and post-valid peer ignored while active preserves across all 3 readers", func(t *testing.T) {
		liveOps := []map[string]any{
			{"id": "rel_peer_0001", "counterpart_name": "Casey", "counterpart_role": "peer", "relationship_type": "peer"},
			op("rel_fixture", "", "", 2, "Taylor.", unnamedDAppEnv("Taylor", 2, "Taylor.")),
			peer("rel_peer_0001", 3, "Peer.", unnamedDAppEnv("PeerFake", 3, "Peer.")),
			op("rel_operator_02", "rel_fixture", "New charter.", 4, "Successor.", nil),
		}
		runCase(t, "Unnamed", liveOps, "", "Taylor", true)

		withFormer := append(append([]map[string]any(nil), liveOps...),
			op("rel_fixture", "", "", 5, "Ghost.", unnamedDAppEnv("Ghost", 5, "Ghost.")),
		)
		checkHistoricalFormerFork(t, withFormer, "Taylor")
	})

	t.Run("active successor naming supersedes former across all 3 readers (omitted role then peer role)", func(t *testing.T) {
		succOmit := op("rel_operator_02", "", "", 5, "Alder.", unnamedDAppEnv("Alder", 5, "Alder."))
		delete(succOmit, "counterpart_role")
		succPeer := op("rel_operator_02", "", "", 6, "Sable.", unnamedDAppEnv("Sable", 6, "Sable."))
		succPeer["counterpart_role"] = "peer"

		prefix := []map[string]any{
			{"id": "rel_peer_0001", "counterpart_name": "Casey", "counterpart_role": "peer", "relationship_type": "peer"},
			op("rel_fixture", "", "", 2, "Taylor.", unnamedDAppEnv("Taylor", 2, "Taylor.")),
			op("rel_operator_02", "rel_fixture", "New charter.", 3, "Successor.", nil),
			succOmit,
		}

		runCase(t, "Unnamed", prefix, "", "Alder", true)

		full := append(append([]map[string]any(nil), prefix...),
			succPeer,
			peer("rel_peer_0001", 7, "Peer after Sable.", unnamedDAppEnv("PeerAfterSable", 7, "Peer after Sable.")),
		)
		runCase(t, "Unnamed", full, "", "Sable", true)

		prefixWithGhost := []map[string]any{
			{"id": "rel_peer_0001", "counterpart_name": "Casey", "counterpart_role": "peer", "relationship_type": "peer"},
			op("rel_fixture", "", "", 2, "Taylor.", unnamedDAppEnv("Taylor", 2, "Taylor.")),
			op("rel_operator_02", "rel_fixture", "New charter.", 3, "Successor.", nil),
			op("rel_fixture", "", "", 4, "Ghost.", unnamedDAppEnv("Ghost", 4, "Ghost.")),
			succOmit,
		}
		checkHistoricalFormerFork(t, prefixWithGhost, "Alder")
		fullWithGhost2 := append(append([]map[string]any(nil), prefixWithGhost...),
			succPeer,
			peer("rel_peer_0001", 7, "Peer after Sable.", unnamedDAppEnv("PeerAfterSable", 7, "Peer after Sable.")),
			op("rel_fixture", "", "", 8, "Ghost2.", unnamedDAppEnv("Ghost2", 8, "Ghost2.")),
		)
		checkHistoricalFormerFork(t, fullWithGhost2, "Sable")
	})

	t.Run("held peer literal peer, omitted role, and contrary operator role after valid operator name across all 3 readers", func(t *testing.T) {
		for _, rc := range []struct {
			label        string
			roleMode     string
			materializes bool
		}{
			{"literal peer", "peer", true},
			{"omitted role", "omitted", false},
			{"contrary operator role", "operator", false},
		} {
			t.Run(rc.label, func(t *testing.T) {
				dir := t.TempDir()
				keyPath, ledgerPath, dbPath := birthFixture(t, dir, "Unnamed")
				unnamedDAppendSigned(t, keyPath, ledgerPath, ledger.EventRelationshipUpsert, 1, map[string]any{
					"id":                "rel_peer_0001",
					"counterpart_name":  "Casey",
					"counterpart_role":  "peer",
					"relationship_type": "peer",
				})
				unnamedDAppendSigned(t, keyPath, ledgerPath, ledger.EventRelationshipUpsert, 1,
					op("rel_fixture", "", "", 2, "Taylor.", unnamedDAppEnv("Taylor", 2, "Taylor.")))

				peerUp := op("rel_peer_0001", "", "", 3, "Peer fake.", unnamedDAppEnv("PeerFake", 3, "Peer fake."))
				switch rc.roleMode {
				case "peer":
					peerUp["counterpart_role"] = "peer"
					peerUp["relationship_type"] = "peer"
				case "omitted":
					delete(peerUp, "counterpart_role")
				case "operator":
					peerUp["counterpart_role"] = "operator"
				}
				unnamedDAppendSigned(t, keyPath, ledgerPath, ledger.EventRelationshipUpsert, 1, peerUp)

				st, err := store.NewForTest(filepath.Join(t.TempDir(), "mirror.db"))
				if err != nil {
					t.Fatal(err)
				}
				defer st.Close()
				evts, err := ledger.ReadAll(ledgerPath)
				if err != nil {
					t.Fatalf("read signed ledger: %v", err)
				}
				for _, ev := range evts {
					if _, err := st.DB().Exec(
						`INSERT INTO ledger (seq, prev, ts, type, ring, payload, content) VALUES (?, ?, ?, ?, ?, ?, '')`,
						ev.Seq, ev.Prev, ev.Timestamp, string(ev.Type), ev.Ring, string(ev.Payload),
					); err != nil {
						t.Fatalf("seed ledger mirror seq %d: %v", ev.Seq, err)
					}
				}
				if got, ok := st.IdentityName(); !ok || got != "Taylor" {
					t.Errorf("Store.IdentityName (%s) = (%q, %v), want (\"Taylor\", true)", rc.label, got, ok)
				}

				cfg := safebootConfig(t, dir, "Unnamed", keyPath, ledgerPath, dbPath)
				a := New(cfg)
				if err := startLiveWithCleanup(t, a); err != nil {
					t.Fatalf("startLive (%s): %v", rc.label, err)
				}
				gotDisp, unread := a.displayName()
				if rc.materializes {
					if reason, safe := a.SafeMode(); safe {
						t.Errorf("boot (%s) entered SAFE unexpectedly: %s", rc.label, reason)
					}
					if gotDisp != "Taylor" || unread {
						t.Errorf("boot displayName (%s) = (%q, unread=%v), want (\"Taylor\", false)", rc.label, gotDisp, unread)
					}
				} else {

					reason, safe := a.SafeMode()
					if !safe {
						t.Errorf("boot (%s) stayed live (displayName=%q, unread=%v); want SAFE entry refusal for Ring 1 role fork", rc.label, gotDisp, unread)
					} else if !strings.Contains(reason, "relationship.upsert") ||
						!strings.Contains(reason, "rel_peer_0001") ||
						!strings.Contains(reason, "must supersede the current one") {
						t.Errorf("boot (%s) entered SAFE for unexpected reason %q; want relationship.upsert fork refusal naming rel_peer_0001", rc.label, reason)
					}
					if gotDisp != "" || !unread {
						t.Errorf("SAFE boot displayName (%s) = (%q, unread=%v), want (\"\", true) [fail-closed unread, never PeerFake]", rc.label, gotDisp, unread)
					}
				}

				slot, err := install.Create(t.TempDir(), 0)
				if err != nil {
					t.Fatal(err)
				}
				b := install.BornAt(slot, ledgerPath)
				if b.State != install.BornNamed || b.Name != "Taylor" {
					t.Errorf("install.BornAt (%s) = %+v, want BornNamed Taylor", rc.label, b)
				}
			})
		}
	})

	t.Run("Control A no name vs Control B unread separation", func(t *testing.T) {
		runCase(t, "Unnamed", nil, "", "", true)
	})
}

func TestUnnamedDChoice3ARecordWinsOneTimeNoticesAndOverlayREADME(t *testing.T) {
	t.Run("overlayREADME row corrected for 3A", func(t *testing.T) {
		doc := string(overlayREADME)
		if strings.Contains(doc, "file > ledger birth name") {
			t.Errorf("overlay_README.md still claims 'file > ledger birth name'")
		}
		if !strings.Contains(doc, "identity_name") {
			t.Errorf("overlay_README.md name row does not explain recording a name via identity_name")
		}
	})

	t.Run("3A birth name wins over data/ui/name with one-time notice to operator and identity", func(t *testing.T) {
		dir := t.TempDir()
		keyPath, ledgerPath, dbPath := birthFixture(t, dir, "Mira")
		cfg := safebootConfig(t, dir, "Mira", keyPath, ledgerPath, dbPath)

		a := New(cfg)
		a.snapshotUILayoutPath(ledgerPath)
		namePath := writeAppUIName(t, a, "FileAlias")

		if err := startLiveWithCleanup(t, a); err != nil {
			t.Fatalf("first start: %v", err)
		}

		if got, unread := a.displayName(); got != "Mira" || unread {
			t.Errorf("3A displayName = (%q, unread=%v), want (\"Mira\", false)", got, unread)
		}
		if st, err := a.buildLiveHandler().GetStats(); err != nil || st.Name != "Mira" || st.NameUnread {
			t.Errorf("3A GetStats = %+v %v, want Mira", st, err)
		}
		if raw, err := os.ReadFile(namePath); err != nil || strings.TrimSpace(string(raw)) != "FileAlias" {
			t.Errorf("host must not delete or rewrite data/ui/name: err=%v content=%q", err, string(raw))
		}

		matches3ANotice := func(content string) bool {
			return strings.Contains(content, "FileAlias") &&
				strings.Contains(content, "Mira") &&
				strings.Contains(content, "data/ui/name") &&
				strings.Contains(content, "identity_name")
		}
		findOpNotices := func(s *App) (undeliveredIDs, pageIDs []string) {
			t.Helper()
			opMsgs, err := s.store.UndeliveredFor("operator")
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range opMsgs {
				if m.ToRole == "operator" && matches3ANotice(m.Content) {
					undeliveredIDs = append(undeliveredIDs, m.ID)
				}
			}
			pageMsgs, err := s.store.PageNotices()
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range pageMsgs {
				if m.ToRole == "operator" && matches3ANotice(m.Content) {
					pageIDs = append(pageIDs, m.ID)
				}
			}
			return undeliveredIDs, pageIDs
		}
		u1, p1 := findOpNotices(a)
		if len(u1) != 1 || len(p1) != 1 || u1[0] == "" || u1[0] != p1[0] {
			t.Fatalf("operator notices on first start = (undelivered=%v, page=%v), want 1 matching non-empty ID", u1, p1)
		}
		firstBootID := u1[0]

		ctx := context.Background()
		facts1, err := a.buildTurnFacts(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		if !matches3ANotice(facts1) {
			t.Fatalf("first turn facts missing 3A name-file notice with recording instructions:\n%s", facts1)
		}
		factsBeforeSuccess, err := a.buildTurnFacts(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(factsBeforeSuccess, "FileAlias") {
			t.Errorf("uncompleted turn prematurely consumed identity name-file notice")
		}
		a.markComposedHarvests(facts1)
		factsAfterSuccess, err := a.buildTurnFacts(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(factsAfterSuccess, "FileAlias") {
			t.Errorf("identity name-file notice repeated after successful turn:\n%s", factsAfterSuccess)
		}
		stopApp(t, a)

		a2 := New(cfg)
		if err := startLiveWithCleanup(t, a2); err != nil {
			t.Fatalf("restart 1 (undelivered): %v", err)
		}
		u2, p2 := findOpNotices(a2)
		if len(u2) != 1 || len(p2) != 1 || u2[0] != firstBootID || p2[0] != firstBootID {
			t.Fatalf("operator notices after undelivered restart = (undelivered=%v, page=%v), want sole original ID %q", u2, p2, firstBootID)
		}
		factsRestart, err := a2.buildTurnFacts(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(factsRestart, "FileAlias") {
			t.Errorf("identity name-file notice repeated after undelivered restart:\n%s", factsRestart)
		}

		items, done, err := a2.buildLiveHandler().TakeOutbox()
		if err != nil {
			t.Fatalf("TakeOutbox on operator page route: %v", err)
		}
		var deliveredID string
		matchedTake := 0
		for _, item := range items {
			if item.To == "operator" && matches3ANotice(item.Content) {
				matchedTake++
				deliveredID = item.ID
			}
		}
		done(true)
		if matchedTake != 1 || deliveredID != firstBootID {
			t.Fatalf("TakeOutbox matched %d operator 3A notices (id=%q), want 1 with first-boot ID %q", matchedTake, deliveredID, firstBootID)
		}
		if u2After, p2After := findOpNotices(a2); len(u2After) != 0 || len(p2After) != 0 {
			t.Fatalf("operator notices immediately after delivery = (undelivered=%v, page=%v), want empty", u2After, p2After)
		}
		stopApp(t, a2)

		a3 := New(cfg)
		if err := startLiveWithCleanup(t, a3); err != nil {
			t.Fatalf("restart 2 (post-delivery): %v", err)
		}
		if u3, p3 := findOpNotices(a3); len(u3) != 0 || len(p3) != 0 {
			t.Errorf("operator notices after post-delivery restart = (undelivered=%v, page=%v), want empty", u3, p3)
		}
		items3, done3, err := a3.buildLiveHandler().TakeOutbox()
		if err != nil {
			t.Fatalf("TakeOutbox after post-delivery restart: %v", err)
		}
		for _, item := range items3 {
			if matches3ANotice(item.Content) {
				t.Errorf("second operator notice emitted after delivery on restart: %+v", item)
			}
		}
		done3(false)
		page, err := a3.store.Notices(ctx, 50)
		if err != nil {
			t.Fatalf("store.Notices after post-delivery restart: %v", err)
		}
		var matchingRows []string
		for _, row := range page.Rows {
			if row.ToRole == "operator" && matches3ANotice(row.Content) {
				matchingRows = append(matchingRows, row.ID)
				if row.Delivered != 1 {
					t.Errorf("original notice %q Delivered = %d, want 1", row.ID, row.Delivered)
				}
			}
		}
		if len(matchingRows) != 1 || matchingRows[0] != firstBootID {
			t.Errorf("operator 3A notices in store.Notices after post-delivery restart = %v, want sole first-boot ID [%q]", matchingRows, firstBootID)
		}
		factsRestart2, err := a3.buildTurnFacts(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(factsRestart2, "FileAlias") {
			t.Errorf("identity name-file notice repeated after post-delivery restart:\n%s", factsRestart2)
		}
	})

	t.Run("silence when data/ui/name is absent or matches record name", func(t *testing.T) {
		for _, tc := range []struct {
			label string
			file  string
		}{
			{"absent", ""},
			{"matches record name", "Mira"},
		} {
			t.Run(tc.label, func(t *testing.T) {
				dir := t.TempDir()
				keyPath, ledgerPath, dbPath := birthFixture(t, dir, "Mira")
				cfg := safebootConfig(t, dir, "Mira", keyPath, ledgerPath, dbPath)
				a := New(cfg)
				if tc.file != "" {
					a.snapshotUILayoutPath(ledgerPath)
					writeAppUIName(t, a, tc.file)
				}
				if err := startLiveWithCleanup(t, a); err != nil {
					t.Fatal(err)
				}
				msgs, err := a.store.UndeliveredMessages()
				if err != nil {
					t.Fatal(err)
				}
				for _, m := range msgs {
					if strings.Contains(m.Content, "data/ui/name") {
						t.Errorf("unexpected operator data/ui/name notice: %q", m.Content)
					}
				}
				facts, err := a.buildTurnFacts(context.Background(), false)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(facts, "data/ui/name") {
					t.Errorf("unexpected identity data/ui/name notice:\n%s", facts)
				}
			})
		}
	})

	t.Run("3A unnamed identity still uses data/ui/name without notice", func(t *testing.T) {
		dir := t.TempDir()
		keyPath, ledgerPath, dbPath := birthFixture(t, dir, "Unnamed")
		cfg := safebootConfig(t, dir, "Unnamed", keyPath, ledgerPath, dbPath)
		a := New(cfg)
		a.snapshotUILayoutPath(ledgerPath)
		writeAppUIName(t, a, "FileAlias")
		if err := startLiveWithCleanup(t, a); err != nil {
			t.Fatal(err)
		}
		if got, unread := a.displayName(); got != "FileAlias" || unread {
			t.Errorf("unnamed with file: (%q, unread=%v), want (\"FileAlias\", false)", got, unread)
		}
		msgs, err := a.store.UndeliveredMessages()
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range msgs {
			if strings.Contains(m.Content, "data/ui/name") {
				t.Errorf("unexpected operator notice for unnamed identity: %q", m.Content)
			}
		}
	})
}

func TestUnnamedDLiveOperatorNoticeBeforeRestartAndUnreadEmptyMirror(t *testing.T) {
	countSupersededNotices := func(st *store.Store, wantFile, wantRec string) int {
		msgs, err := st.UndeliveredMessages()
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, m := range msgs {
			if strings.Contains(m.Content, "data/ui/name") && strings.Contains(m.Content, wantFile) && strings.Contains(m.Content, wantRec) {
				n++
			}
		}
		return n
	}

	t.Run("post-boot data/ui/name edit notifies operator before restart", func(t *testing.T) {
		dir := t.TempDir()
		keyPath, ledgerPath, dbPath := birthFixture(t, dir, "Mira")
		cfg := safebootConfig(t, dir, "Mira", keyPath, ledgerPath, dbPath)
		a := New(cfg)
		if err := startLiveWithCleanup(t, a); err != nil {
			t.Fatal(err)
		}
		if got := countSupersededNotices(a.store, "PostBootAlias", "Mira"); got != 0 {
			t.Fatalf("before edit: got %d notices, want 0", got)
		}
		writeAppUIName(t, a, "PostBootAlias")
		st, err := a.statsState()
		if err != nil {
			t.Fatalf("statsState after post-boot edit: %v", err)
		}
		if st.Name != "Mira" || st.NameUnread {
			t.Errorf("statsState Name=(%q, unread=%v), want (Mira, false)", st.Name, st.NameUnread)
		}
		if got := countSupersededNotices(a.store, "PostBootAlias", "Mira"); got != 1 {
			t.Fatalf("after post-boot edit before restart: got %d operator notices, want 1", got)
		}

		if _, err := a.statsState(); err != nil {
			t.Fatalf("second statsState: %v", err)
		}
		if got := countSupersededNotices(a.store, "PostBootAlias", "Mira"); got != 1 {
			t.Fatalf("after second statsState: got %d operator notices, want 1", got)
		}
	})

	t.Run("first live naming commit superseding existing file notifies operator before restart", func(t *testing.T) {
		dir := t.TempDir()
		keyPath, ledgerPath, dbPath := birthFixture(t, dir, "Unnamed")
		cfg := safebootConfig(t, dir, "Unnamed", keyPath, ledgerPath, dbPath)
		a := New(cfg)
		a.snapshotUILayoutPath(ledgerPath)
		writeAppUIName(t, a, "PreExistingAlias")
		if err := startLiveWithCleanup(t, a); err != nil {
			t.Fatal(err)
		}
		if got, unread := a.displayName(); got != "PreExistingAlias" || unread {
			t.Fatalf("before live naming: (%q, %v), want (PreExistingAlias, false)", got, unread)
		}
		if got := countSupersededNotices(a.store, "PreExistingAlias", "Sable"); got != 0 {
			t.Fatalf("before live naming: got %d notices, want 0", got)
		}
		if err := a.engine.RecordConversationTurn("operator", "Yes, our charter holds and let us call you Sable."); err != nil {
			t.Fatal(err)
		}
		if _, err := a.engine.ExecuteAction(context.Background(), "verb", "commit", map[string]any{
			"variant":           "relationship.upsert",
			"id":                "rel_operator_01",
			"supersedes":        "rel_fixture",
			"counterpart_name":  "Elena",
			"counterpart_role":  "operator",
			"trust_level":       "deep",
			"autonomy_level":    "trusted",
			"relationship_type": "operator",
			"charter_text":      "Our founding charter.",
			"identity_name":     "Sable",
		}); err != nil {
			t.Fatalf("live naming commit: %v", err)
		}

		a.markComposedHarvests("")
		if got, unread := a.displayName(); got != "Sable" || unread {
			t.Errorf("after live naming before restart: (%q, %v), want (Sable, false)", got, unread)
		}
		if got := countSupersededNotices(a.store, "PreExistingAlias", "Sable"); got != 1 {
			t.Fatalf("after live naming before restart: got %d operator notices, want 1", got)
		}

		if _, err := a.statsState(); err != nil {
			t.Fatal(err)
		}
		if got := countSupersededNotices(a.store, "PreExistingAlias", "Sable"); got != 1 {
			t.Fatalf("after statsState: got %d operator notices, want 1", got)
		}
	})

	t.Run("unread boot with file alias and open empty-mirror store fails closed", func(t *testing.T) {
		dir := t.TempDir()
		st, err := store.New(filepath.Join(dir, "empty_mirror.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()

		if n, ok := st.IdentityName(); n != "" || !ok {
			t.Fatalf("empty mirror IdentityName = (%q, %v), want (%q, true)", n, ok, "")
		}
		led := filepath.Join(dir, "ledger.jsonl")
		a := New(&Config{Identity: IdentityConfig{LedgerPath: led}})
		a.store = st
		a.birth = birthRead{read: false}
		a.snapshotUILayoutPath(led)
		writeAppUIName(t, a, "FileAlias")
		if got, unread := a.displayName(); got != "" || !unread {
			t.Errorf("unread boot with empty mirror and data/ui/name: (%q, unread=%v), want (%q, true)", got, unread, "")
		}
	})
}

func TestUnnamedDLiveNamingPreservedAcrossRuntimeSAFETransition(t *testing.T) {
	dir := t.TempDir()
	keyPath, ledgerPath, dbPath := birthFixture(t, dir, "Unnamed")
	cfg := safebootConfig(t, dir, "Unnamed", keyPath, ledgerPath, dbPath)
	a := New(cfg)
	a.snapshotUILayoutPath(ledgerPath)
	writeAppUIName(t, a, "CosmeticAlias")
	if err := startLiveWithCleanup(t, a); err != nil {
		t.Fatal(err)
	}
	if got, unread := a.displayName(); got != "CosmeticAlias" || unread {
		t.Fatalf("before live naming: displayName=(%q, unread=%v), want (CosmeticAlias, false)", got, unread)
	}
	if err := a.engine.RecordConversationTurn("operator", "Yes, let us record your name as Sable."); err != nil {
		t.Fatal(err)
	}
	if _, err := a.engine.ExecuteAction(context.Background(), "verb", "commit", map[string]any{
		"variant":           "relationship.upsert",
		"id":                "rel_operator_01",
		"supersedes":        "rel_fixture",
		"counterpart_name":  "Elena",
		"counterpart_role":  "operator",
		"trust_level":       "deep",
		"autonomy_level":    "trusted",
		"relationship_type": "operator",
		"charter_text":      "Our founding charter.",
		"identity_name":     "Sable",
	}); err != nil {
		t.Fatalf("live Ring 1 naming commit: %v", err)
	}
	if got, unread := a.displayName(); got != "Sable" || unread {
		t.Fatalf("after live naming: displayName=(%q, unread=%v), want (Sable, false)", got, unread)
	}

	a.integrityLost(safeRecordAtRuntime, errors.New("test runtime ledger integrity fault"))
	if _, safe := a.SafeMode(); !safe {
		t.Fatal("expected SAFE mode after integrityLost")
	}

	if got, unread := a.displayName(); got != "Sable" || unread {
		t.Errorf("after runtime SAFE transition: displayName=(%q, unread=%v), want (Sable, false)", got, unread)
	}
	st, err := a.statsState()
	if err != nil {
		t.Fatalf("statsState after runtime SAFE transition: %v", err)
	}
	if st.Name != "Sable" || st.NameUnread {
		t.Errorf("after runtime SAFE transition: statsState=(%q, unread=%v), want (Sable, false)", st.Name, st.NameUnread)
	}
	p, err := a.composer.ComposeSafeTurn("", "", "", false, 0, nil)
	if err != nil {
		t.Fatalf("ComposeSafeTurn after runtime SAFE transition: %v", err)
	}
	foundIdentity := false
	for _, sec := range p.Sections {
		if sec.Name == "Identity" {
			foundIdentity = true
			if !strings.HasPrefix(sec.Content, "You are Sable.\n\n") {
				t.Errorf("after runtime SAFE transition: composer opening = %.160q, want prefix %q", sec.Content, "You are Sable.\n\n")
			}
			if strings.Contains(sec.Content, "CosmeticAlias") || strings.Contains(sec.Content, "holds no name") {
				t.Errorf("after runtime SAFE transition: composer opening leaked cosmetic/empty claim: %.200q", sec.Content)
			}
		}
	}
	if !foundIdentity {
		t.Fatal("rig: no Identity section in ComposeSafeTurn")
	}
}

type countingUINameReader struct {
	r io.Reader
	n int
}

func (c *countingUINameReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

func TestUINameBoundedReadUnit(t *testing.T) {
	t.Run("one_mib_counting_reader_stops_at_257_bytes", func(t *testing.T) {
		cr := &countingUINameReader{r: bytes.NewReader(bytes.Repeat([]byte("a"), 1<<20))}
		if got, ok := readUINameBounded(cr); got != "" || ok {
			t.Fatalf("readUINameBounded(1 MiB) = (%q, %v), want (\"\", false)", got, ok)
		}
		if cr.n != uiNameMaxFileByte+1 {
			t.Fatalf("readUINameBounded(1 MiB) read %d bytes, want exact bound %d", cr.n, uiNameMaxFileByte+1)
		}
	})

	t.Run("exact_256_bytes_accepted_257_refused", func(t *testing.T) {
		exact256 := "Mira" + strings.Repeat(" ", uiNameMaxFileByte-5) + "\n"
		if len(exact256) != uiNameMaxFileByte {
			t.Fatalf("rig: len(exact256) = %d", len(exact256))
		}
		cr256 := &countingUINameReader{r: strings.NewReader(exact256)}
		if got, ok := readUINameBounded(cr256); got != "Mira" || !ok {
			t.Fatalf("readUINameBounded(256B) = (%q, %v), want (\"Mira\", true)", got, ok)
		}
		exact257 := "Mira" + strings.Repeat(" ", uiNameMaxFileByte-4) + "\n"
		if len(exact257) != uiNameMaxFileByte+1 {
			t.Fatalf("rig: len(exact257) = %d", len(exact257))
		}
		cr257 := &countingUINameReader{r: strings.NewReader(exact257)}
		if got, ok := readUINameBounded(cr257); got != "" || ok {
			t.Fatalf("readUINameBounded(257B) = (%q, %v), want (\"\", false)", got, ok)
		}
		if cr257.n != uiNameMaxFileByte+1 {
			t.Fatalf("readUINameBounded(257B) read %d bytes, want %d", cr257.n, uiNameMaxFileByte+1)
		}
	})

	t.Run("disk_one_mib_file_and_directory_refused", func(t *testing.T) {
		dir := t.TempDir()
		led := filepath.Join(dir, "ledger.jsonl")
		a := New(&Config{Identity: IdentityConfig{LedgerPath: led}})
		a.snapshotUILayoutPath(led)
		uiDir := a.uiOverlayDir()
		if err := os.MkdirAll(uiDir, 0o700); err != nil {
			t.Fatal(err)
		}
		namePath := filepath.Join(uiDir, uiNameFileName)
		if err := os.WriteFile(namePath, bytes.Repeat([]byte("M"), 1<<20), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, ok := a.uiNameFromFile(); got != "" || ok {
			t.Fatalf("uiNameFromFile(1 MiB file) = (%q, %v), want (\"\", false)", got, ok)
		}
		if err := os.Remove(namePath); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(namePath, 0o700); err != nil {
			t.Fatal(err)
		}
		if got, ok := a.uiNameFromFile(); got != "" || ok {
			t.Fatalf("uiNameFromFile(directory) = (%q, %v), want (\"\", false)", got, ok)
		}
	})
}

func TestUINameSupersededSingleNoticeConsistency(t *testing.T) {
	dir := t.TempDir()
	_, ledgerPath, _ := birthFixture(t, dir, "Mira")
	st, err := store.NewForTest(filepath.Join(t.TempDir(), "mirror.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	evts, err := ledger.ReadAll(ledgerPath)
	if err != nil {
		t.Fatalf("read signed ledger: %v", err)
	}
	for _, ev := range evts {
		if _, err := st.DB().Exec(
			`INSERT INTO ledger (seq, prev, ts, type, ring, payload, content) VALUES (?, ?, ?, ?, ?, ?, '')`,
			ev.Seq, ev.Prev, ev.Timestamp, string(ev.Type), ev.Ring, string(ev.Payload),
		); err != nil {
			t.Fatalf("seed ledger mirror seq %d: %v", ev.Seq, err)
		}
	}
	if _, err := st.DB().Exec(`
		CREATE TEMP TRIGGER test_mutate_name_after_outbox
		AFTER INSERT ON outbox
		BEGIN
			UPDATE ledger
			SET payload = replace(payload, '"Mira"', '"SecondRec"')
			WHERE payload LIKE '%"Mira"%';
		END;
	`); err != nil {
		t.Fatalf("install temp trigger: %v", err)
	}

	a := New(&Config{Identity: IdentityConfig{LedgerPath: ledgerPath}})
	a.store = st
	a.birth = birthRead{read: true, name: "Mira"}
	a.snapshotUILayoutPath(ledgerPath)
	writeAppUIName(t, a, "FirstAlias")

	var parts []string
	a.appendUINameSupersededNotice(&parts)

	if afterName, ok := a.store.IdentityName(); !ok || afterName != "SecondRec" {
		t.Fatalf("rig: post-outbox IdentityName = (%q, %v), want (\"SecondRec\", true) proving trigger fired", afterName, ok)
	}

	wantKey := uiNameSupersededKey("Mira", "FirstAlias")
	wantNoticeID := "ui_name_superseded_" + wantKey
	ids, err := a.store.OutboxIDsUnder(wantNoticeID)
	if err != nil {
		t.Fatalf("OutboxIDsUnder: %v", err)
	}
	if len(ids) != 1 || ids[0] != wantNoticeID {
		t.Fatalf("operator outbox IDs = %v, want [%s]", ids, wantNoticeID)
	}
	if len(parts) != 1 {
		t.Fatalf("identity turn-fact notices = %d, want 1", len(parts))
	}
	if !strings.Contains(parts[0], `"FirstAlias"`) || !strings.Contains(parts[0], `"Mira"`) || strings.Contains(parts[0], "SecondRec") {
		t.Fatalf("identity turn-fact notice = %q, want FirstAlias/Mira without SecondRec (diverged across second read)", parts[0])
	}
	if a.composedUINameKey != wantKey {
		t.Fatalf("composedUINameKey = %q, want %q (diverged across second read)", a.composedUINameKey, wantKey)
	}
}
