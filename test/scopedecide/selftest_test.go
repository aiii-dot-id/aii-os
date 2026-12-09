//go:build unix

package main

import (
	"strings"
	"testing"
)

func TestTheSelfTestAsksTheCallsAndHoldsEachRefusalToItsReason(t *testing.T) {
	dir := t.TempDir()
	rc, out, msg := call(selfTest, dir, runToken)
	if rc != 0 || !strings.HasPrefix(out, "race scope self-test: PASS (") {
		t.Fatalf("self-test: %d %q %s", rc, out, msg)
	}
	if rc, _, msg := call(selfTest, dir, runToken); rc != 1 || !strings.Contains(msg, "test scope: self-test: ") {
		t.Fatalf("a second self-test over the first one's fixtures: %d %q", rc, msg)
	}
	if err := refused("a case", 1, "plan: something else", "duplicate test assignment"); err == nil || !strings.Contains(err.Error(), "refused for another reason") {
		t.Fatalf("a refusal for another reason passed: %v", err)
	}
	if err := refused("a case", 0, "", "duplicate test assignment"); err == nil || !strings.Contains(err.Error(), "was accepted") {
		t.Fatalf("an acceptance passed: %v", err)
	}
	if err := refused("a case", 1, "plan: duplicate test assignment: TestA", "duplicate test assignment"); err != nil {
		t.Fatalf("the refusal it asserts: %v", err)
	}
	if rc, _, _ := call(selfTest, dir); rc != 2 {
		t.Fatal("self-test with a word missing: want 2")
	}
}
