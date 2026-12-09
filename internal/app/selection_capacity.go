package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/consolewin"
	"github.com/aiii-dot-id/aii-os/internal/hostcap"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/pluginfacility"
	"github.com/aiii-dot-id/aii-os/internal/vulkancap"
)

func pluginAdmissionPolicy(cfg Config) pluginfacility.AdmissionPolicy {
	return pluginfacility.AdmissionPolicy{
		ReserveBytes:        cfg.Plugins.Runtime.AdmissionMemoryReserveBytes,
		BudgetBytes:         cfg.Plugins.Runtime.AdmissionMemoryBudgetBytes,
		MaxConcurrentStarts: cfg.Plugins.Runtime.MaxConcurrentStarts,
		DeviceReserveBytes:  maps.Clone(cfg.Plugins.Runtime.AdmissionDeviceReserveBytes),
	}
}

func measureSelectionResources(ctx context.Context, query time.Duration) (pluginfacility.Availability, error) {
	return measureSelectionFacts(ctx, packagefmt.HostPlatform(), query, hostCapacity{}.Measure, vulkanProbe)
}

func measureSelectionFacts(ctx context.Context, platform string, query time.Duration, host func() pluginfacility.Availability, vulkan func() (string, []string, error)) (pluginfacility.Availability, error) {
	if err := ctx.Err(); err != nil {
		return pluginfacility.Availability{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, selectionMeasurement(query))
	defer cancel()
	a := host()
	a.Devices = make(map[string]pluginfacility.DeviceAvailability)
	switch platform {
	case "macos":

		if runtime.GOARCH == "arm64" && a.HostKnown {
			raw, err := selectionQuery(ctx, query, "/usr/sbin/system_profiler", "SPDisplaysDataType", "-json")
			if err == nil && hasAppleMetal(raw) {
				a.Devices["metal"] = pluginfacility.DeviceAvailability{Known: true, Total: a.HostTotal, Available: a.HostAvailable, Unified: true}
			}
		}
	case "linux", "windows":
		if probe, args, err := vulkan(); err == nil {
			var d pluginfacility.DeviceAvailability
			switch raw, err := selectionQuery(ctx, query, probe, args...); {
			case err == nil:
				if d, _ = parseVulkanCapacity(raw); !d.Known {
					d.Why = vulkanProbeUnreadable
				}
			case platform == "linux" && vulkanProbeAbsent(probe):

				d.Why = vulkanProbeNotInstalled
			default:
				d.Why = vulkanProbeFailed(ctx, query, err)
			}
			a.Devices["vulkan"] = d
		} else {
			a.Devices["vulkan"] = pluginfacility.DeviceAvailability{Why: "the Vulkan probe could not be located"}
		}
		path := "/usr/bin/nvidia-smi"
		if platform == "windows" {
			root := os.Getenv("SystemRoot")
			if !filepath.IsAbs(root) {
				break
			}
			path = filepath.Join(root, "System32", "nvidia-smi.exe")
		}

		raw, err := selectionQuery(ctx, query, path, "--id=0", "--query-gpu=memory.total,memory.free,compute_mode", "--format=csv,noheader,nounits")
		if err == nil {
			if d, ok := parseNvidiaCapacity(raw); ok {
				a.Devices["cuda"] = d
			}
		}
	}
	return a, nil
}

const vulkanProbeNotInstalled = "the Vulkan probe (" + vulkancap.Helper + ") is not installed beside aii"

const vulkanProbeUnreadable = "the Vulkan probe answered, but its answer was not a valid device capacity"

func vulkanProbeFailed(ctx context.Context, query time.Duration, err error) string {
	if errors.Is(err, errQueryBound) {
		return fmt.Sprintf("the Vulkan probe did not answer within %d ms (plugins.runtime.hardware_query_ms)", query.Milliseconds())
	}
	if ctx.Err() != nil {
		return "the Vulkan probe did not finish before the selection measurement ended"
	}
	var exited *exec.ExitError
	if errors.As(err, &exited) {
		if why := vulkancap.FailureReason(exited.ExitCode()); why != "" {
			return why
		}
	}
	return "the Vulkan probe could not run to completion"
}

func vulkanProbeAbsent(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, fs.ErrNotExist)
}

func parseVulkanCapacity(raw []byte) (pluginfacility.DeviceAvailability, bool) {
	var c vulkancap.Capacity
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&c) != nil || c.Total <= 0 || c.Available < 0 || c.Available > c.Total {
		return pluginfacility.DeviceAvailability{}, false
	}
	if d.Decode(new(any)) != io.EOF {
		return pluginfacility.DeviceAvailability{}, false
	}
	return pluginfacility.DeviceAvailability{Known: true, Total: c.Total, Available: c.Available}, true
}

const (
	hardwareQueryDefaultMs = 2000
	hardwareQueryMinMs     = 100
	hardwareQueryMaxMs     = 60000
)

func validHardwareQueryMs(ms int) error {
	if ms != 0 && (ms < hardwareQueryMinMs || ms > hardwareQueryMaxMs) {
		return fmt.Errorf("plugins.runtime.hardware_query_ms must be zero (take the default, %d) or between %d and %d", hardwareQueryDefaultMs, hardwareQueryMinMs, hardwareQueryMaxMs)
	}
	return nil
}

func (r PluginRuntimeConfig) hardwareQuery() time.Duration {
	if r.HardwareQueryMs <= 0 {
		return hardwareQueryDefaultMs * time.Millisecond
	}
	return time.Duration(r.HardwareQueryMs) * time.Millisecond
}

func selectionMeasurement(query time.Duration) time.Duration {
	return 2*query + time.Second
}

var errQueryBound = fmt.Errorf("the query's own bound: %w", context.DeadlineExceeded)

func selectionQuery(ctx context.Context, bound time.Duration, path string, args ...string) ([]byte, error) {
	if !hostcap.Can(hostcap.Subprocess).Available {
		return nil, errors.New("hardware query unavailable on this topology")
	}
	qctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	own, _ := qctx.Deadline()
	outer, measured := ctx.Deadline()
	ownFirst := !measured || own.Before(outer)
	var out limitedSelectionOutput
	if err := selectionCommand(qctx, &out, path, args...).Run(); err != nil {
		if qerr := qctx.Err(); qerr != nil {
			if ownFirst && errors.Is(qerr, context.DeadlineExceeded) {
				return nil, errQueryBound
			}
			return nil, qerr
		}
		return nil, err
	}
	return out.Bytes(), nil
}

func selectionCommand(ctx context.Context, out io.Writer, path string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Stdout, cmd.Stderr = out, io.Discard
	cmd.WaitDelay = 250 * time.Millisecond
	consolewin.Hide(cmd)
	return cmd
}

type limitedSelectionOutput struct{ buffer bytes.Buffer }

func (b *limitedSelectionOutput) Len() int      { return b.buffer.Len() }
func (b *limitedSelectionOutput) Bytes() []byte { return b.buffer.Bytes() }

func (b *limitedSelectionOutput) Write(p []byte) (int, error) {
	if len(p) > (64<<10)-b.Len() {
		return 0, errors.New("hardware query exceeded 64 KiB")
	}
	return b.buffer.Write(p)
}

func parseNvidiaCapacity(raw []byte) (pluginfacility.DeviceAvailability, bool) {
	fields := strings.Split(strings.TrimSpace(string(raw)), ",")
	if len(fields) != 3 || strings.TrimSpace(fields[2]) != "Default" {
		return pluginfacility.DeviceAvailability{}, false
	}
	total, e1 := strconv.ParseInt(strings.TrimSpace(fields[0]), 10, 64)
	free, e2 := strconv.ParseInt(strings.TrimSpace(fields[1]), 10, 64)
	if e1 != nil || e2 != nil || total <= 0 || free < 0 || free > total || total > math.MaxInt64/(1<<20) {
		return pluginfacility.DeviceAvailability{}, false
	}
	return pluginfacility.DeviceAvailability{Known: true, Total: total << 20, Available: free << 20}, true
}

func hasAppleMetal(raw []byte) bool {
	var facts struct {
		Displays []struct {
			Vendor string `json:"spdisplays_vendor"`
			Family string `json:"spdisplays_mtlgpufamilysupport"`
			Metal  string `json:"spdisplays_metal"`
		} `json:"SPDisplaysDataType"`
	}
	if json.Unmarshal(raw, &facts) != nil {
		return false
	}
	for _, d := range facts.Displays {
		if d.Vendor != "sppci_vendor_Apple" {
			continue
		}
		version := strings.TrimPrefix(d.Family, "spdisplays_metal")
		v, err := strconv.Atoi(version)
		if (err == nil && v > 0) || d.Metal == "spdisplays_supported" {
			return true
		}
	}
	return false
}
