package pluginfacility

import (
	"errors"
	"strings"
	"testing"
)

func TestTheOperatorsDeviceReserveIsKeptBack(t *testing.T) {
	need := 3 * gib

	f := New(Config{Capacity: deviceCapacity{
		"vulkan": {Known: true, Total: 8 * gib, Available: 4 * gib},
	}})
	f.policy = Policy{Admission: AdmissionPolicy{DeviceReserveBytes: map[string]int64{"vulkan": 2 * gib}}}
	ok, why, never := f.admissibleLocked(&admitWaiter{}, Prepared{HostBytes: gib, DeviceBytes: &need, Backend: "vulkan"})
	if ok || never != nil || !strings.Contains(why, "2.0 GB kept back by plugins.runtime.admission_device_reserve_bytes") {
		t.Fatalf("3 GB on 8 GB total / 4 GB free with 2 GB reserve: ok=%t why=%q never=%v", ok, why, never)
	}

	f.policy = Policy{Admission: AdmissionPolicy{DeviceReserveBytes: map[string]int64{"vulkan": 6 * gib}}}
	ok, why, never = f.admissibleLocked(&admitWaiter{}, Prepared{HostBytes: gib, DeviceBytes: &need, Backend: "vulkan"})
	var na *NeverAdmissibleError
	if ok || !errors.As(never, &na) || !strings.Contains(na.Remedy, "plugins.runtime.admission_device_reserve_bytes.vulkan") {
		t.Fatalf("3 GB on 8 GB total with 6 GB reserve must return NeverAdmissibleError naming key: ok=%t why=%q never=%v", ok, why, never)
	}

	f.policy = Policy{}
	if ok, why, never := f.admissibleLocked(&admitWaiter{}, Prepared{HostBytes: gib, DeviceBytes: &need, Backend: "vulkan"}); !ok || never != nil {
		t.Fatalf("with no reserve, 3 GB on 4 GB free must admit: ok=%t why=%q never=%v", ok, why, never)
	}

	ft := New(Config{Capacity: deviceCapacity{
		"vulkan": {Known: true, Total: 8 * gib, Available: gib},
	}})
	ft.policy = Policy{Admission: AdmissionPolicy{DeviceReserveBytes: map[string]int64{"vulkan": 2 * gib}}}
	zero := int64(0)
	if ok, why, never := ft.admissibleLocked(&admitWaiter{}, Prepared{HostBytes: gib, DeviceBytes: &zero, Backend: "vulkan"}); !ok || never != nil {
		t.Fatalf("explicit zero DeviceBytes on discrete device with free < reserve must admit: ok=%t why=%q never=%v", ok, why, never)
	}
	pos := gib
	if ok, why, never := ft.admissibleLocked(&admitWaiter{}, Prepared{HostBytes: gib, DeviceBytes: &pos, Backend: "vulkan"}); ok || never != nil || !strings.Contains(why, "2.0 GB kept back by plugins.runtime.admission_device_reserve_bytes") {
		t.Fatalf("positive DeviceBytes on discrete device with free < reserve must wait: ok=%t why=%q never=%v", ok, why, never)
	}

	fu := New(Config{Capacity: deviceCapacity{
		"vulkan": {Known: true, Total: 8 * gib, Available: 4 * gib, Unified: true},
	}})
	fu.policy = Policy{Admission: AdmissionPolicy{DeviceReserveBytes: map[string]int64{"vulkan": 6 * gib}}}
	if ok, why, never := fu.admissibleLocked(&admitWaiter{}, Prepared{HostBytes: gib, DeviceBytes: &zero, Backend: "vulkan"}); !ok || never != nil {
		t.Fatalf("unified device must ignore DeviceReserveBytes: ok=%t why=%q never=%v", ok, why, never)
	}

	a1 := AdmissionPolicy{DeviceReserveBytes: map[string]int64{"vulkan": 1, "cuda": 2}}
	a2 := AdmissionPolicy{DeviceReserveBytes: map[string]int64{"vulkan": 3, "cuda": 2}}
	if a1.DeviceReserveKey() != "cuda=2,vulkan=1," {
		t.Fatalf("DeviceReserveKey=%q, want %q", a1.DeviceReserveKey(), "cuda=2,vulkan=1,")
	}
	i1 := intentOf("x", "", "", "", Policy{Admission: a1})
	i2 := intentOf("x", "", "", "", Policy{Admission: a2})
	if !strings.Contains(i1, "cuda=2,vulkan=1,") || i1 == i2 {
		t.Fatalf("intentOf did not bind DeviceReserveKey: i1=%q i2=%q", i1, i2)
	}

	for _, bad := range []map[string]int64{
		{"cpu": 1},
		{"Vulkan": 1},
		{"vulkan": -1},
		{"": 1},
		{"cuda+vulkan": 1},
		{strings.Repeat("a", 33): 1},
	} {
		if CheckDeviceReserve(bad) == nil {
			t.Errorf("CheckDeviceReserve accepted invalid input %v", bad)
		}
	}
	if err := CheckDeviceReserve(map[string]int64{"vulkan": 0, "cuda": 1 << 40}); err != nil {
		t.Errorf("CheckDeviceReserve refused valid input: %v", err)
	}
}
