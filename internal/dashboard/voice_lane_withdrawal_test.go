package dashboard

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestStreamLaneWithdrawsOnlyItsOwnSentOpen(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	module, err := staticFS.ReadFile("static/voice-stream.js")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err = os.WriteFile(filepath.Join(dir, "stream.mjs"), module, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), node, "--input-type=module", "-e", `
import assert from "node:assert/strict";
import {StreamLane, decodeStreamFrame, STREAM_PCM, STREAM_END} from "./stream.mjs";
function make() {
  const sent=[], frames=[];
  const lane=new StreamLane({rate:16000, channels:1, mode:"conversation",
    sendFrame:b=>frames.push(decodeStreamFrame(b).kind),sendJSON:m=>sent.push(m.voice.action)});
  return {lane,sent,frames};
}
const pending=make();
pending.lane.open();
pending.lane.chunk(new Float32Array([0.25]));
pending.lane.abort();
assert.deepEqual(pending.sent,["open","abort"],"cancel did not reach the host while open was pending");
pending.lane.abort();
pending.lane.onState({state:"open",session_id:"late"});
assert.deepEqual(pending.sent,["open","abort"],"late admission sent a second abort");
assert.deepEqual(pending.frames,[],"abandoned capture was sent");
const queued=make();
let withdrawals=0;
queued.lane.onClosed=()=>{withdrawals++};
queued.lane.abort(); queued.lane.abort();
assert.deepEqual(queued.sent,[],"a queued lane cancelled its predecessor");
assert.equal(withdrawals,1,"a never-sent lane stayed queued or retired twice");
const drained=make();
drained.lane.open(); drained.lane.chunk(new Float32Array([0.5])); drained.lane.end();
assert.deepEqual(drained.sent,["open"]);
drained.lane.onState({state:"open",session_id:"draining"});
assert.deepEqual(drained.frames,[STREAM_PCM,STREAM_END]);
assert.deepEqual(drained.sent,["open","close"]);
`)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("StreamLane: %s: %v", out, err)
	}
}
