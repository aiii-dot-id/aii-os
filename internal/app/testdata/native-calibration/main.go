package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"

	sdk "github.com/aiii-dot-id/aii-plugin-sdk/pkg/aiiosdk"
)

type calibrationEvent struct {
	Stream   string `json:"stream_id"`
	Sequence uint64 `json:"sequence"`
}

func main() {
	p := sdk.New("id.example.calibration-fixture")
	p.Describe("observe", sdk.Descriptor{
		Summary:      "Record one host calibration delivery",
		Effects:      sdk.EffectsWriteLocal,
		Capabilities: []string{"ring4.kv"},
		Input:        "schemas/observe_in.json",
		Output:       "schemas/observe_out.json",
	})
	p.Handle("observe", observe)
	if err := p.Serve("fixture-ready"); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func observe(c sdk.Call) (any, error) {
	var event calibrationEvent
	if err := json.Unmarshal(c.Arguments, &event); err != nil {
		return nil, err
	}
	if event.Stream == "" || event.Sequence == 0 {
		return nil, fmt.Errorf("fixture delivery needs a stream and sequence")
	}
	key := "observation/" + event.Stream + "/" + strconv.FormatUint(event.Sequence, 10)
	if _, err := sdk.KV.Put(key, "received"); err != nil {
		return nil, err
	}
	return map[string]any{"accepted": true, "stream_id": event.Stream, "sequence": event.Sequence}, nil
}
