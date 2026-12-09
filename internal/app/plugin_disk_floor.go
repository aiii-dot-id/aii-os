package app

import "github.com/aiii-dot-id/aii-os/internal/pluginhost"

var (
	diskFloorPercentSetting = cognitionSetting{key: "plugins.runtime.disk_floor_percent", min: 1, max: 100, unit: "percent of the volume", zero: true,
		def: fixed(pluginhost.DefaultDiskFloorPercent),
		num: func(c *Config) *int { return &c.Plugins.Runtime.DiskFloorPercent }}

	diskFloorCapSetting = cognitionSetting{key: "plugins.runtime.disk_floor_cap_mb", min: 1, max: 1 << 20, unit: "MiB", zero: true,
		def: fixed(int(pluginhost.DefaultDiskFloorCapBytes >> 20)),
		num: func(c *Config) *int { return &c.Plugins.Runtime.DiskFloorCapMB }}
)

func isDiskFloorKey(key string) bool {
	return key == diskFloorPercentSetting.key || key == diskFloorCapSetting.key
}

func diskFloorOf(c Config) pluginhost.DiskFloor {
	return pluginhost.DiskFloor{
		Percent:  diskFloorPercentSetting.n(c),
		CapBytes: int64(diskFloorCapSetting.n(c)) << 20,
	}
}
