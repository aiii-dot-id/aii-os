package install

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
)

func unnamedDInstallEnv(name string, turn uint64, excerpt string) map[string]any {
	return map[string]any{
		"schema":  "aii.identity_name.v1",
		"name":    name,
		"turn":    turn,
		"excerpt": excerpt,
		"basis":   "conversation_turn",
	}
}

func unnamedDInstallOp(id, charter string, turn uint64, excerpt string, env any) map[string]any {
	m := map[string]any{
		"id":                        id,
		"counterpart_name":          "Elena",
		"counterpart_role":          "operator",
		"relationship_type":         "founding_operator",
		"operator_approval_excerpt": excerpt,
		"operator_approval_turn":    turn,
		"approval_basis":            "conversation_turn",
	}
	if charter != "" {
		m["charter_text"] = charter
	}
	if env != nil {
		m["identity_name_record"] = env
	}
	return m
}

func writeSlotUIName(t *testing.T, slot, name string) {
	t.Helper()
	p := filepath.Join(slot, "data", "ui", "name")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestUnnamedDBornAtRing1And3APrecedence(t *testing.T) {
	kp, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}

	t.Run("3A birth name wins over data/ui/name", func(t *testing.T) {
		slot, err := Create(t.TempDir(), 0)
		if err != nil {
			t.Fatal(err)
		}
		lp := filepath.Join(slot, "data", "ledger.jsonl")
		lg, err := ledger.New(lp)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := lg.Append(ledger.EventRing0Genesis, 0, map[string]any{"name": "Mira", "fingerprint": kp.Fingerprint()}, kp); err != nil {
			t.Fatal(err)
		}
		lg.Close()
		writeSlotUIName(t, slot, "FileAlias")

		b := BornAt(slot, lp)
		if b.State != BornNamed || b.Name != "Mira" {
			t.Fatalf("3A birth over file: got %+v, want {State:BornNamed Name:\"Mira\"}", b)
		}
	})

	t.Run("unnamed birth uses data/ui/name until Ring 1 name then Ring 1 wins and 4A supersedes", func(t *testing.T) {
		slot, err := Create(t.TempDir(), 0)
		if err != nil {
			t.Fatal(err)
		}
		lp := filepath.Join(slot, "data", "ledger.jsonl")
		lg, err := ledger.New(lp)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := lg.Append(ledger.EventRing0Genesis, 0, map[string]any{"name": "Unnamed", "fingerprint": kp.Fingerprint()}, kp); err != nil {
			t.Fatal(err)
		}
		writeSlotUIName(t, slot, "FileAlias")
		b0 := BornAt(slot, lp)
		if b0.State != BornNoName || b0.Name != "FileAlias" {
			t.Fatalf("unnamed with file: got %+v, want {State:BornNoName Name:\"FileAlias\"}", b0)
		}

		if _, err := lg.Append(ledger.EventRelationshipUpsert, 1,
			unnamedDInstallOp("rel_operator_01", "Charter.", 1, "Taylor.", unnamedDInstallEnv("Taylor", 1, "Taylor.")), kp); err != nil {
			t.Fatal(err)
		}
		b1 := BornAt(slot, lp)
		if b1.State != BornNamed || b1.Name != "Taylor" {
			t.Fatalf("Ring 1 over file: got %+v, want {State:BornNamed Name:\"Taylor\"}", b1)
		}

		if _, err := lg.Append(ledger.EventRelationshipUpsert, 1,
			unnamedDInstallOp("rel_operator_01", "", 2, "Sable.", unnamedDInstallEnv("Sable", 2, "Sable.")), kp); err != nil {
			t.Fatal(err)
		}
		lg.Close()
		b2 := BornAt(slot, lp)
		if b2.State != BornNamed || b2.Name != "Sable" {
			t.Fatalf("4A Ring 1 rename: got %+v, want {State:BornNamed Name:\"Sable\"}", b2)
		}
	})
}

func TestUnnamedDBornAtCitationConflictSuccessionAndFailureAfterMatch(t *testing.T) {
	kp, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}

	makeSlotLedger := func(t *testing.T, birth string, ops []map[string]any) (string, string) {
		t.Helper()
		slot, err := Create(t.TempDir(), 0)
		if err != nil {
			t.Fatal(err)
		}
		lp := filepath.Join(slot, "data", "ledger.jsonl")
		lg, err := ledger.New(lp)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := lg.Append(ledger.EventRing0Genesis, 0, map[string]any{"name": birth, "fingerprint": kp.Fingerprint()}, kp); err != nil {
			t.Fatal(err)
		}
		for _, op := range ops {
			if _, err := lg.Append(ledger.EventRelationshipUpsert, 1, op, kp); err != nil {
				t.Fatal(err)
			}
		}
		lg.Close()
		writeSlotUIName(t, slot, "FileAlias")
		return slot, lp
	}

	t.Run("conflicting turn is CouldNotTell without file fallback", func(t *testing.T) {
		slot, lp := makeSlotLedger(t, "Mira", []map[string]any{
			unnamedDInstallOp("rel_operator_01", "Charter.", 7, "Taylor.", unnamedDInstallEnv("Taylor", 8, "Taylor.")),
		})
		b := BornAt(slot, lp)
		if b.State != CouldNotTell || b.Name != "" {
			t.Fatalf("conflicting turn: got %+v, want CouldNotTell with empty name", b)
		}
	})

	t.Run("conflicting excerpt is CouldNotTell without file fallback", func(t *testing.T) {
		slot, lp := makeSlotLedger(t, "Mira", []map[string]any{
			unnamedDInstallOp("rel_operator_01", "Charter.", 7, "Taylor.", unnamedDInstallEnv("Taylor", 7, "Other.")),
		})
		b := BornAt(slot, lp)
		if b.State != CouldNotTell || b.Name != "" {
			t.Fatalf("conflicting excerpt: got %+v, want CouldNotTell with empty name", b)
		}
	})

	t.Run("malformed v1 before later valid v1 is CouldNotTell", func(t *testing.T) {
		slot, lp := makeSlotLedger(t, "Mira", []map[string]any{
			unnamedDInstallOp("rel_operator_01", "Charter.", 1, "Bad.", unnamedDInstallEnv("Unnamed", 1, "Bad.")),
			unnamedDInstallOp("rel_operator_01", "", 2, "Taylor.", unnamedDInstallEnv("Taylor", 2, "Taylor.")),
		})
		b := BornAt(slot, lp)
		if b.State != CouldNotTell || b.Name != "" {
			t.Fatalf("malformed v1 before valid v1: got %+v, want CouldNotTell", b)
		}
	})

	t.Run("succession former vs current and held peer across all 3 role inputs", func(t *testing.T) {

		peerLit := unnamedDInstallOp("rel_peer_0001", "", 2, "Peer lit.", unnamedDInstallEnv("PeerLiteral", 2, "Peer lit."))
		peerLit["counterpart_role"] = "peer"
		peerLit["relationship_type"] = "peer"
		peerOmit := unnamedDInstallOp("rel_peer_0001", "", 3, "Peer omit.", unnamedDInstallEnv("PeerOmitted", 3, "Peer omit."))
		delete(peerOmit, "counterpart_role")
		peerOp := unnamedDInstallOp("rel_peer_0001", "", 4, "Peer op.", unnamedDInstallEnv("PeerContraryOp", 4, "Peer op."))

		succ := unnamedDInstallOp("rel_operator_02", "Charter 2.", 5, "Successor.", nil)
		succ["supersedes"] = "rel_operator_01"
		slot, lp := makeSlotLedger(t, "Unnamed", []map[string]any{
			{"id": "rel_peer_0001", "counterpart_name": "Casey", "counterpart_role": "peer", "relationship_type": "peer"},
			unnamedDInstallOp("rel_operator_01", "Charter 1.", 1, "Taylor.", unnamedDInstallEnv("Taylor", 1, "Taylor.")),
			peerLit,
			peerOmit,
			peerOp,
			succ,
			unnamedDInstallOp("rel_operator_01", "", 6, "Ghost.", unnamedDInstallEnv("Ghost", 6, "Ghost.")),
		})
		b := BornAt(slot, lp)
		if b.State != BornNamed || b.Name != "Taylor" {
			t.Fatalf("succession preserving Taylor and ignoring all 3 post-valid peer role inputs & former: got %+v, want BornNamed Taylor", b)
		}

		succPeerRole := unnamedDInstallOp("rel_operator_02", "", 7, "Sable.", unnamedDInstallEnv("Sable", 7, "Sable."))
		succPeerRole["counterpart_role"] = "peer"
		slot2, lp2 := makeSlotLedger(t, "Unnamed", []map[string]any{
			{"id": "rel_peer_0001", "counterpart_name": "Casey", "counterpart_role": "peer", "relationship_type": "peer"},
			unnamedDInstallOp("rel_operator_01", "Charter 1.", 1, "Taylor.", unnamedDInstallEnv("Taylor", 1, "Taylor.")),
			succ,
			unnamedDInstallOp("rel_operator_01", "", 6, "Ghost.", unnamedDInstallEnv("Ghost", 6, "Ghost.")),
			succPeerRole,
			peerLit,
			peerOmit,
			peerOp,
			unnamedDInstallOp("rel_operator_01", "", 8, "Ghost2.", unnamedDInstallEnv("Ghost2", 8, "Ghost2.")),
		})
		b2 := BornAt(slot2, lp2)
		if b2.State != BornNamed || b2.Name != "Sable" {
			t.Fatalf("active successor naming Sable ignoring trailing peer & former: got %+v, want BornNamed Sable", b2)
		}
	})

	t.Run("failure-after-match corrupt tail returns CouldNotTell", func(t *testing.T) {
		slot, lp := makeSlotLedger(t, "Unnamed", []map[string]any{
			unnamedDInstallOp("rel_operator_01", "Charter.", 1, "Taylor.", unnamedDInstallEnv("Taylor", 1, "Taylor.")),
		})
		f, err := os.OpenFile(lp, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString("{truncated corrupt tail\n"); err != nil {
			f.Close()
			t.Fatal(err)
		}
		f.Close()

		b := BornAt(slot, lp)
		if b.State != CouldNotTell || b.Name != "" {
			t.Fatalf("failure-after-match: got %+v, want CouldNotTell (never partial match)", b)
		}
	})
}

func writeGzipSegment(t *testing.T, path string, lines []string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	for _, l := range lines {
		if _, err := gz.Write([]byte(l + "\n")); err != nil {
			t.Fatal(err)
		}
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func marshalEventLine(t *testing.T, kp *crypto.KeyPair, evts []struct {
	typ     ledger.EventType
	ring    int
	payload map[string]any
}) []string {
	t.Helper()
	d := t.TempDir()
	lp := filepath.Join(d, "ledger.jsonl")
	lg, err := ledger.New(lp)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evts {
		if _, err := lg.Append(e.typ, e.ring, e.payload, kp); err != nil {
			lg.Close()
			t.Fatal(err)
		}
	}
	lg.Close()
	raw, err := os.ReadFile(lp)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, b := range bytes.Split(bytes.TrimRight(raw, "\n"), []byte("\n")) {
		if len(b) > 0 {
			lines = append(lines, string(b))
		}
	}
	return lines
}

func TestUnnamedDBornAtSealedTailAbsentAndCompletenessControls(t *testing.T) {
	kp, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}

	newSlot := func(t *testing.T) (string, string) {
		t.Helper()
		slot, err := Create(t.TempDir(), 0)
		if err != nil {
			t.Fatal(err)
		}
		writeSlotUIName(t, slot, "FileAlias")
		return slot, filepath.Join(slot, "data", "ledger.jsonl")
	}

	linesNamed := marshalEventLine(t, kp, []struct {
		typ     ledger.EventType
		ring    int
		payload map[string]any
	}{
		{ledger.EventRing0Genesis, 0, map[string]any{"name": "Lark", "fingerprint": kp.Fingerprint()}},
		{ledger.EventSystemWitnessed, 0, map[string]any{}},
	})

	linesTwoSeg := marshalEventLine(t, kp, []struct {
		typ     ledger.EventType
		ring    int
		payload map[string]any
	}{
		{ledger.EventRing0Genesis, 0, map[string]any{"name": "Unnamed", "fingerprint": kp.Fingerprint()}},
		{ledger.EventSystemWitnessed, 0, map[string]any{}},
		{ledger.EventRelationshipUpsert, 1, unnamedDInstallOp("rel_operator_01", "Charter.", 1, "Taylor.", unnamedDInstallEnv("Taylor", 1, "Taylor."))},
		{ledger.EventSystemWitnessed, 0, map[string]any{}},
	})

	linesThreeEvents := marshalEventLine(t, kp, []struct {
		typ     ledger.EventType
		ring    int
		payload map[string]any
	}{
		{ledger.EventRing0Genesis, 0, map[string]any{"name": "Unnamed", "fingerprint": kp.Fingerprint()}},
		{ledger.EventSystemWitnessed, 0, map[string]any{}},
		{ledger.EventRelationshipUpsert, 1, unnamedDInstallOp("rel_operator_01", "Charter.", 2, "Sable.", unnamedDInstallEnv("Sable", 2, "Sable."))},
	})

	t.Run("tail absent after intact single sealed segment keeps birth name over file", func(t *testing.T) {
		slot, lp := newSlot(t)
		writeGzipSegment(t, filepath.Join(filepath.Dir(lp), "segment-1-2.jsonl.gz"), linesNamed)

		b := BornAt(slot, lp)
		if b.State != BornNamed || b.Name != "Lark" {
			t.Fatalf("intact sealed-only single segment: got %+v, want BornNamed Lark", b)
		}
	})

	t.Run("tail absent after intact multi-segment sealed walk reads Ring 1 name", func(t *testing.T) {
		slot, lp := newSlot(t)
		writeGzipSegment(t, filepath.Join(filepath.Dir(lp), "segment-1-2.jsonl.gz"), linesTwoSeg[:2])
		writeGzipSegment(t, filepath.Join(filepath.Dir(lp), "segment-3-4.jsonl.gz"), linesTwoSeg[2:])

		b := BornAt(slot, lp)
		if b.State != BornNamed || b.Name != "Taylor" {
			t.Fatalf("intact sealed-only multi-segment: got %+v, want BornNamed Taylor", b)
		}
	})

	t.Run("tail absent after intact unnamed sealed segment uses data/ui/name fallback", func(t *testing.T) {
		slot, lp := newSlot(t)
		writeGzipSegment(t, filepath.Join(filepath.Dir(lp), "segment-1-2.jsonl.gz"), linesTwoSeg[:2])

		b := BornAt(slot, lp)
		if b.State != BornNoName || b.Name != "FileAlias" {
			t.Fatalf("intact sealed-only unnamed: got %+v, want BornNoName FileAlias", b)
		}
	})

	t.Run("static segment gap mid-walk returns CouldNotTell", func(t *testing.T) {
		slot, lp := newSlot(t)
		writeGzipSegment(t, filepath.Join(filepath.Dir(lp), "segment-1-2.jsonl.gz"), linesNamed)
		writeGzipSegment(t, filepath.Join(filepath.Dir(lp), "segment-5-6.jsonl.gz"), linesTwoSeg[2:])

		b := BornAt(slot, lp)
		if b.State != CouldNotTell || b.Name != "" {
			t.Fatalf("static segment gap: got %+v, want CouldNotTell with empty name", b)
		}
	})

	t.Run("listed last segment vanishes before stream with absent tail returns CouldNotTell", func(t *testing.T) {
		slot, lp := newSlot(t)
		seg2 := filepath.Join(filepath.Dir(lp), "segment-3-4.jsonl.gz")
		writeGzipSegment(t, filepath.Join(filepath.Dir(lp), "segment-1-2.jsonl.gz"), linesTwoSeg[:2])
		writeGzipSegment(t, seg2, linesTwoSeg[2:])

		b := bornAt(slot, lp, func() {
			if err := os.Remove(seg2); err != nil {
				t.Fatalf("remove seg2: %v", err)
			}
		})
		if b.State != CouldNotTell || b.Name != "" {
			t.Fatalf("vanished segment with absent tail: got %+v, want CouldNotTell with empty name", b)
		}
	})

	t.Run("listed last segment vanishes before stream with empty tail returns CouldNotTell", func(t *testing.T) {
		slot, lp := newSlot(t)
		seg2 := filepath.Join(filepath.Dir(lp), "segment-3-4.jsonl.gz")
		writeGzipSegment(t, filepath.Join(filepath.Dir(lp), "segment-1-2.jsonl.gz"), linesTwoSeg[:2])
		writeGzipSegment(t, seg2, linesTwoSeg[2:])
		if err := os.WriteFile(lp, nil, 0o600); err != nil {
			t.Fatal(err)
		}

		b := bornAt(slot, lp, func() {
			if err := os.Remove(seg2); err != nil {
				t.Fatalf("remove seg2: %v", err)
			}
		})
		if b.State != CouldNotTell || b.Name != "" {
			t.Fatalf("vanished segment with empty tail: got %+v, want CouldNotTell with empty name", b)
		}
	})

	t.Run("unreadable tail directory after intact sealed segment returns CouldNotTell", func(t *testing.T) {
		slot, lp := newSlot(t)
		writeGzipSegment(t, filepath.Join(filepath.Dir(lp), "segment-1-2.jsonl.gz"), linesNamed)
		if err := os.Mkdir(lp, 0o700); err != nil {
			t.Fatal(err)
		}

		b := BornAt(slot, lp)
		if b.State != CouldNotTell || b.Name != "" {
			t.Fatalf("directory at tail path: got %+v, want CouldNotTell with empty name", b)
		}
	})

	t.Run("corrupt tail after intact sealed segment returns CouldNotTell", func(t *testing.T) {
		slot, lp := newSlot(t)
		writeGzipSegment(t, filepath.Join(filepath.Dir(lp), "segment-1-2.jsonl.gz"), linesNamed)
		if err := os.WriteFile(lp, []byte("{corrupt tail json\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		b := BornAt(slot, lp)
		if b.State != CouldNotTell || b.Name != "" {
			t.Fatalf("corrupt tail after sealed segment: got %+v, want CouldNotTell with empty name", b)
		}
	})

	t.Run("corrupt first sealed segment with absent tail returns CouldNotTell", func(t *testing.T) {
		slot, lp := newSlot(t)
		seg1 := filepath.Join(filepath.Dir(lp), "segment-1-2.jsonl.gz")
		if err := os.WriteFile(seg1, []byte("not-a-gzip-stream"), 0o600); err != nil {
			t.Fatal(err)
		}

		b := BornAt(slot, lp)
		if b.State != CouldNotTell || b.Name != "" {
			t.Fatalf("corrupt first sealed segment: got %+v, want CouldNotTell with empty name", b)
		}
	})

	t.Run("corrupt second sealed segment with absent tail returns CouldNotTell", func(t *testing.T) {
		slot, lp := newSlot(t)
		writeGzipSegment(t, filepath.Join(filepath.Dir(lp), "segment-1-2.jsonl.gz"), linesNamed)
		seg2 := filepath.Join(filepath.Dir(lp), "segment-3-4.jsonl.gz")
		if err := os.WriteFile(seg2, []byte("not-a-gzip-stream"), 0o600); err != nil {
			t.Fatal(err)
		}

		b := BornAt(slot, lp)
		if b.State != CouldNotTell || b.Name != "" {
			t.Fatalf("corrupt second sealed segment: got %+v, want CouldNotTell with empty name", b)
		}
	})

	t.Run("later Ring 1 name in active tail after sealed birth segment wins", func(t *testing.T) {
		slot, lp := newSlot(t)
		writeGzipSegment(t, filepath.Join(filepath.Dir(lp), "segment-1-2.jsonl.gz"), linesThreeEvents[:2])
		if err := os.WriteFile(lp, []byte(linesThreeEvents[2]+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		b := BornAt(slot, lp)
		if b.State != BornNamed || b.Name != "Sable" {
			t.Fatalf("later Ring 1 name in tail: got %+v, want BornNamed Sable", b)
		}
	})
}

func TestUnnamedDBornAtThirtyOneSealedSegmentsTenMBWallTime(t *testing.T) {
	kp, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	slot, err := Create(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	writeSlotUIName(t, slot, "FileAlias")
	lp := filepath.Join(slot, "data", "ledger.jsonl")
	dataDir := filepath.Dir(lp)

	genesisLines := marshalEventLine(t, kp, []struct {
		typ     ledger.EventType
		ring    int
		payload map[string]any
	}{
		{ledger.EventRing0Genesis, 0, map[string]any{"name": "Unnamed", "fingerprint": kp.Fingerprint()}},
		{ledger.EventSystemWitnessed, 0, map[string]any{}},
	})
	var genEvt, closeTmpl ledger.Event
	if err := genEvt.UnmarshalJSON([]byte(genesisLines[0])); err != nil {
		t.Fatalf("unmarshal genesis: %v", err)
	}
	if err := closeTmpl.UnmarshalJSON([]byte(genesisLines[1])); err != nil {
		t.Fatalf("unmarshal close template: %v", err)
	}
	nameLines := marshalEventLine(t, kp, []struct {
		typ     ledger.EventType
		ring    int
		payload map[string]any
	}{
		{ledger.EventRing0Genesis, 0, map[string]any{"name": "Unnamed", "fingerprint": kp.Fingerprint()}},
		{ledger.EventRelationshipUpsert, 1, unnamedDInstallOp("rel_operator_01", "Charter.", 2, "Cairn.", unnamedDInstallEnv("Cairn", 2, "Cairn."))},
	})
	var nameTmpl ledger.Event
	if err := nameTmpl.UnmarshalJSON([]byte(nameLines[1])); err != nil {
		t.Fatalf("unmarshal naming template: %v", err)
	}

	const (
		numSegments      = 31
		targetCompressed = 10 * 1024 * 1024
		perSegMinBytes   = (targetCompressed / numSegments) + 8192
		fillerRawBytes   = 4096
	)

	var rng uint64 = 0x9e3779b97f4a7c15
	nextHex := func(rawLen int) string {
		raw := make([]byte, rawLen)
		for i := 0; i < rawLen; i += 8 {
			rng ^= rng >> 12
			rng ^= rng << 25
			rng ^= rng >> 27
			v := rng * 0x2545f4914f6cdd1d
			for j := 0; j < 8 && i+j < rawLen; j++ {
				raw[i+j] = byte(v >> (8 * j))
			}
		}
		return hex.EncodeToString(raw)
	}

	hashHex := func(b []byte) string {
		h := sha256.Sum256(b)
		return hex.EncodeToString(h[:])
	}

	var (
		seq             uint64 = 1
		prevHash        string
		totalCompressed int64
		totalUncomp     int64
		totalEvents     int
	)
	baseTS := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

	for segIdx := 1; segIdx <= numSegments; segIdx++ {
		firstSeq := seq
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		writeEvt := func(e ledger.Event) {
			raw, merr := e.MarshalJSON()
			if merr != nil {
				t.Fatalf("marshal seq %d: %v", e.Seq, merr)
			}
			if _, werr := gz.Write(raw); werr != nil {
				t.Fatalf("gzip write seq %d: %v", e.Seq, werr)
			}
			if _, werr := gz.Write([]byte{'\n'}); werr != nil {
				t.Fatalf("gzip nl seq %d: %v", e.Seq, werr)
			}
			prevHash = hashHex(e.EntryBytes())
			totalUncomp += int64(len(raw) + 1)
			totalEvents++
			seq++
		}

		if segIdx == 1 {
			writeEvt(genEvt)
		}

		for {
			payload := []byte(`{"blob":"` + nextHex(fillerRawBytes) + `"}`)
			fe := ledger.Event{
				Seq:       seq,
				Prev:      prevHash,
				Timestamp: baseTS.Add(time.Duration(seq) * time.Millisecond).Format(time.RFC3339Nano),
				Type:      ledger.EventSystemWitnessed,
				Ring:      0,
				Content:   hashHex(payload),
				Payload:   payload,
			}
			writeEvt(fe)
			if err := gz.Flush(); err != nil {
				t.Fatalf("gzip flush: %v", err)
			}
			if buf.Len() >= perSegMinBytes {
				break
			}
		}

		if segIdx == numSegments {
			ne := ledger.Event{
				Seq:       seq,
				Prev:      prevHash,
				Timestamp: baseTS.Add(time.Duration(seq) * time.Millisecond).Format(time.RFC3339Nano),
				Type:      ledger.EventRelationshipUpsert,
				Ring:      1,
				Content:   hashHex(nameTmpl.Payload),
				Payload:   nameTmpl.Payload,
				Sig:       nameTmpl.Sig,
			}
			writeEvt(ne)
		}

		ce := ledger.Event{
			Seq:       seq,
			Prev:      prevHash,
			Timestamp: baseTS.Add(time.Duration(seq) * time.Millisecond).Format(time.RFC3339Nano),
			Type:      ledger.EventSystemWitnessed,
			Ring:      0,
			Content:   hashHex(closeTmpl.Payload),
			Payload:   closeTmpl.Payload,
			Sig:       closeTmpl.Sig,
		}
		writeEvt(ce)
		lastSeq := seq - 1

		if err := gz.Close(); err != nil {
			t.Fatalf("gzip close seg %d: %v", segIdx, err)
		}
		segPath := filepath.Join(dataDir, fmt.Sprintf("segment-%d-%d.jsonl.gz", firstSeq, lastSeq))
		if err := os.WriteFile(segPath, buf.Bytes(), 0o600); err != nil {
			t.Fatalf("write seg %d: %v", segIdx, err)
		}
		totalCompressed += int64(buf.Len())
	}

	if totalCompressed < targetCompressed {
		t.Fatalf("synthetic record compressed size %d < required %d", totalCompressed, targetCompressed)
	}

	t0 := time.Now()
	b := BornAt(slot, lp)
	wall := time.Since(t0)

	t.Logf("BornAt timing: segments=%d compressed_bytes=%d (%.2f MiB) uncompressed_bytes=%d events=%d wall=%s (%d ms) state=%v name=%q",
		numSegments, totalCompressed, float64(totalCompressed)/(1024*1024), totalUncomp, totalEvents, wall, wall.Milliseconds(), b.State, b.Name)
	if b.State != BornNamed || b.Name != "Cairn" {
		t.Fatalf("31-segment 10 MiB BornAt: got %+v, want BornNamed Cairn", b)
	}
}
