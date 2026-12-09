//go:build !windows

package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestOutcomeDetailsOpensIntendedSignedRecordInBrowser(t *testing.T) {
	chrome := needChrome(t)
	a, unrelated := setupOutcomeDetailsApp(t)
	ctx := t.Context()

	beforeCommit := a.ledger.LastSeq()
	if _, err := a.handleMessage(ctx, "RUN_COMMIT_SAME_NUMBER"); err != nil {
		t.Fatalf("commit turn: %v", err)
	}
	commitSeq := a.ledger.LastSeq()
	if commitSeq <= beforeCommit {
		t.Fatalf("commit turn wrote no signed entry: before=%d after=%d", beforeCommit, commitSeq)
	}
	if _, err := a.handleMessage(ctx, "RUN_NONLEDGER_RECALL"); err != nil {
		t.Fatalf("recall turn: %v", err)
	}

	results := queryAllToolResults(t, a)
	var commitConvSeq, recallConvSeq uint64
	for _, r := range results {
		switch r.Details.Tool {
		case "commit":
			commitConvSeq = r.Sequence
		case "recall":
			recallConvSeq = r.Sequence
		}
	}
	unrelatedAtCommit, ok1 := unrelated[commitConvSeq]
	if !ok1 || commitConvSeq == 0 || commitConvSeq == commitSeq {
		t.Fatalf("fixture collision check failed: commitConvSeq=%d commitSeq=%d ok=%v", commitConvSeq, commitSeq, ok1)
	}
	if _, ok2 := unrelated[recallConvSeq]; !ok2 || recallConvSeq == 0 {
		t.Fatalf("fixture collision check failed: recallConvSeq=%d not in unrelated ledger entries", recallConvSeq)
	}

	page := openInChrome(t, chrome, a.dashboard.Origin(), "/#/chat")
	verifyOutcomeDetailsInBrowser(t, page, commitSeq, commitConvSeq, unrelatedAtCommit)
}

func verifyOutcomeDetailsInBrowser(t *testing.T, page *cdp, commitSeq, commitConvSeq uint64, unrelatedMarker string) {
	t.Helper()
	await := func(what, pred string) string {
		t.Helper()
		got, err := page.evalRetry(awaitJS(pred, 20000), true, 30*time.Second, 3)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if strings.HasPrefix(got, "TIMEOUT") {
			t.Fatalf("%s: %s", what, got)
		}
		return got
	}

	raw := await("chat renders commit and recall outcome rows", `
		const rows = [...document.querySelectorAll('#thread-inner .turn-receipt')];
		const commitRow = rows.find(r => r.textContent.includes('other step'));
		const recallRow = rows.find(r => r.textContent.includes('recalled'));
		last = 'rows=' + rows.length + ' commit=' + !!commitRow + ' recall=' + !!recallRow;
		if (!commitRow || !recallRow) return null;
		const commitLink = commitRow.querySelector('a.receipt-view');
		const recallLink = recallRow.querySelector('a.receipt-view');
		return JSON.stringify({
			commitHref: commitLink ? (commitLink.getAttribute('href') || '') : '',
			commitText: commitLink ? commitLink.textContent.trim() : '',
			recallHref: recallLink ? (recallLink.getAttribute('href') || '') : '',
			recallHidden: !!recallRow.hidden,
			recallHasAll: !!recallRow.querySelector('details.receipt-all')
		});
	`)
	var obs struct {
		CommitHref   string `json:"commitHref"`
		CommitText   string `json:"commitText"`
		RecallHref   string `json:"recallHref"`
		RecallHidden bool   `json:"recallHidden"`
		RecallHasAll bool   `json:"recallHasAll"`
	}
	if err := json.Unmarshal([]byte(raw), &obs); err != nil {
		t.Fatalf("parse browser outcome observation %q: %v", raw, err)
	}
	wantHref := fmt.Sprintf("#/identity/record/%d", commitSeq)
	if obs.CommitText != "Details" || obs.CommitHref != wantHref {
		t.Fatalf("commit outcome Details link = (%q, %q), want (\"Details\", %q) (colliding conv turn_seq=%d)",
			obs.CommitText, obs.CommitHref, wantHref, commitConvSeq)
	}
	if obs.RecallHidden || !obs.RecallHasAll {
		t.Fatalf("non-ledger recall outcome row missing or hid 'Every record, in order': %+v", obs)
	}
	if obs.RecallHref != "" {
		t.Fatalf("non-ledger recall step unexpectedly rendered Details link %q", obs.RecallHref)
	}

	await("click Details on commit outcome row", `
		const commitRow = [...document.querySelectorAll('#thread-inner .turn-receipt')].find(r => r.textContent.includes('other step'));
		if (!commitRow) return null;
		commitRow.querySelector('details.receipt').open = true;
		const link = commitRow.querySelector('a.receipt-view');
		if (!link) return null;
		link.click();
		return 'ok';
	`)

	await("record page opens exact signed commit entry and not colliding unrelated entry", fmt.Sprintf(`
		const item = document.getElementById('record-%d');
		const det = document.getElementById('record-detail-%d');
		const txt = det ? det.textContent : '';
		last = 'hash=' + location.hash + ' current=' + (item && item.getAttribute('aria-current')) +
			' open=' + (item && item.classList.contains('record__item--open')) +
			' det=' + txt.slice(0, 260);
		if (location.hash !== '#/identity/record/%d') return null;
		if (!item || item.getAttribute('aria-current') !== 'true' || !item.classList.contains('record__item--open')) return null;
		if (!txt.includes('INTENDED_COMMIT_RECORD_TARGET')) return null;
		if (txt.includes(%q)) return null;
		return 'ok';
	`, commitSeq, commitSeq, commitSeq, unrelatedMarker))
}
