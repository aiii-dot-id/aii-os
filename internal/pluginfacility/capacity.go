package pluginfacility

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

type Availability struct {
	HostKnown     bool
	HostTotal     int64
	HostAvailable int64

	Devices map[string]DeviceAvailability
}

type DeviceAvailability struct {
	Known            bool
	Total, Available int64

	Unified bool

	Why string
}

func DeviceDomains(backend string) []string {
	var out []string
	for _, d := range strings.FieldsFunc(backend, func(r rune) bool { return r == '+' || r == '_' }) {
		if d != "" && d != "cpu" && !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}

type Capacity interface {
	Measure() Availability
}

type UnknownCapacity struct{}

func (UnknownCapacity) Measure() Availability { return Availability{} }

type AdmissionPolicy struct {
	ReserveBytes int64

	BudgetBytes int64

	MaxConcurrentStarts int

	DeviceReserveBytes map[string]int64
}

func CheckDeviceReserve(m map[string]int64) error {
	for dom, n := range m {
		if !ValidDeviceDomain(dom) {
			return fmt.Errorf("admission_device_reserve_bytes: %q is not an accelerator domain's name (lowercase letters and digits, as a backend names it: vulkan, cuda, metal; not cpu)", dom)
		}
		if n < 0 {
			return fmt.Errorf("admission_device_reserve_bytes.%s %d is outside its bounds: 0 or more bytes", dom, n)
		}
	}
	return nil
}

func ValidDeviceDomain(name string) bool {
	if name == "" || name == "cpu" || len(name) > 32 {
		return false
	}
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

func (a AdmissionPolicy) deviceReserve(dom string) int64 { return max(a.DeviceReserveBytes[dom], 0) }

func (a AdmissionPolicy) DeviceReserveKey() string {
	doms := make([]string, 0, len(a.DeviceReserveBytes))
	for d, n := range a.DeviceReserveBytes {
		if n > 0 {
			doms = append(doms, d)
		}
	}
	slices.Sort(doms)
	var b strings.Builder
	for _, d := range doms {
		fmt.Fprintf(&b, "%s=%d,", d, a.DeviceReserveBytes[d])
	}
	return b.String()
}

func (a AdmissionPolicy) Equal(b AdmissionPolicy) bool {
	return a.ReserveBytes == b.ReserveBytes &&
		a.BudgetBytes == b.BudgetBytes &&
		a.MaxConcurrentStarts == b.MaxConcurrentStarts &&
		maps.Equal(a.DeviceReserveBytes, b.DeviceReserveBytes)
}

const DefaultNativeEnvelopeBytes int64 = 1 << 30

func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/float64(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%d MB", n>>20)
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d B", n)
}
