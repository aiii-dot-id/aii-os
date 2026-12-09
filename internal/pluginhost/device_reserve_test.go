package pluginhost

import (
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/pluginfacility"
)

func TestSelectionKeepsTheOperatorsDeviceReserveBack(t *testing.T) {
	const gib = int64(1) << 30
	device := 5 * gib
	p := AcceleratorProfile{
		MemoryBytes:          gib,
		DeviceMemoryBytes:    &device,
		RequiredAccelerators: []string{"vulkan"},
	}
	a := pluginfacility.Availability{
		HostKnown:     true,
		HostTotal:     64 * gib,
		HostAvailable: 60 * gib,
		Devices: map[string]pluginfacility.DeviceAvailability{
			"vulkan": {Known: true, Total: 8 * gib, Available: 7 * gib},
		},
	}
	reserve := func(n int64) pluginfacility.AdmissionPolicy {
		return pluginfacility.AdmissionPolicy{DeviceReserveBytes: map[string]int64{"vulkan": n}}
	}

	if fixed, momentary := capacityRefusals(p, a, pluginfacility.AdmissionPolicy{}); len(fixed)+len(momentary) != 0 {
		t.Fatalf("5 GB on a discrete device with 7 GB free and no reserve: fixed=%+v momentary=%+v", fixed, momentary)
	}

	fixed, momentary := capacityRefusals(p, a, reserve(4*gib))
	if len(fixed) != 1 || len(momentary) != 0 {
		t.Fatalf("expected 1 fixed refusal and 0 momentary when total-reserve < need: fixed=%+v momentary=%+v", fixed, momentary)
	}
	if !strings.Contains(fixed[0].words, "the operator's reserve leaves 4.00 GB of it for plugins") {
		t.Fatalf("fixed refusal words missing operator reserve figure: %+v", fixed[0])
	}
	if want := "set plugins.runtime.admission_device_reserve_bytes.vulkan to 3221225472 or less"; fixed[0].remedy != want {
		t.Fatalf("fixed refusal remedy=%q, want %q", fixed[0].remedy, want)
	}

	fixed, momentary = capacityRefusals(p, a, reserve(2*gib+gib/2))
	if len(fixed) != 0 || len(momentary) != 1 {
		t.Fatalf("expected 0 fixed and 1 momentary wait when available-reserve < need: fixed=%+v momentary=%+v", fixed, momentary)
	}
	if !strings.Contains(momentary[0].words, "kept back by the operator's reserve") {
		t.Fatalf("momentary refusal words missing operator reserve cause: %+v", momentary[0])
	}

	tight := a
	tight.Devices = map[string]pluginfacility.DeviceAvailability{
		"vulkan": {Known: true, Total: 8 * gib, Available: gib},
	}
	zero := int64(0)
	q := p
	q.DeviceMemoryBytes = &zero
	if fixed, momentary := capacityRefusals(q, tight, reserve(2*gib)); len(fixed)+len(momentary) != 0 {
		t.Fatalf("explicit zero device_memory_bytes on discrete device with free < reserve must be accepted: fixed=%+v momentary=%+v", fixed, momentary)
	}
	pos := gib
	qPos := p
	qPos.DeviceMemoryBytes = &pos
	fixed, momentary = capacityRefusals(qPos, tight, reserve(2*gib))
	if len(fixed) != 0 || len(momentary) != 1 || !strings.Contains(momentary[0].words, "kept back by the operator's reserve") {
		t.Fatalf("positive device_memory_bytes on discrete device with free < reserve must wait momentarily: fixed=%+v momentary=%+v", fixed, momentary)
	}

	unified := a
	unified.Devices = map[string]pluginfacility.DeviceAvailability{
		"vulkan": {Known: true, Total: 8 * gib, Available: 7 * gib, Unified: true},
	}
	if fixed, momentary := capacityRefusals(q, unified, reserve(7*gib)); len(fixed)+len(momentary) != 0 {
		t.Fatalf("unified device must stay governed by host reserve: fixed=%+v momentary=%+v", fixed, momentary)
	}
}
