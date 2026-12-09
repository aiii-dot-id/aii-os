package app

import (
	"strings"
	"time"
)

const (
	fsGranFineLocal = 100 * time.Millisecond
	fsGranOneSecond = 1 * time.Second
	fsGranTwoSecond = 2 * time.Second

	winDriveRemovable uint32 = 2
	winDriveFixed     uint32 = 3
	winDriveRemote    uint32 = 4
	winDriveRAMDisk   uint32 = 6
)

func linuxFSCTimeGran(fsType uint64) time.Duration {
	switch fsType & 0xffffffff {
	case 0x01021994,
		0x858458f6,
		0x9123683e,
		0x58465342,
		0xf2f52010:
		return fsGranFineLocal
	case 0xef53,
		0x4d44,
		0x2011bab0,
		0x2fc12fc1,
		0x3153464a:
		return fsGranTwoSecond
	default:
		return 0
	}
}

func darwinFSCTimeGran(fsTypeName string) time.Duration {
	switch strings.ToLower(strings.TrimSpace(fsTypeName)) {
	case "apfs":
		return fsGranFineLocal
	case "hfs":
		return fsGranOneSecond
	case "msdos", "exfat":
		return fsGranTwoSecond
	default:
		return 0
	}
}

func windowsVolumeRootFromFinalPath(finalPath string) (string, bool) {
	p := finalPath
	if strings.HasPrefix(p, `\\?\`) {
		p = p[4:]
		if len(p) >= 4 && strings.EqualFold(p[:4], `UNC\`) {
			return "", false
		}
	} else if strings.HasPrefix(p, `\\`) {
		return "", false
	}
	if len(p) < 3 {
		return "", false
	}
	drive := p[0]
	if !((drive >= 'A' && drive <= 'Z') || (drive >= 'a' && drive <= 'z')) {
		return "", false
	}
	if p[1] != ':' || p[2] != '\\' {
		return "", false
	}
	if drive >= 'a' && drive <= 'z' {
		drive -= 'a' - 'A'
	}
	return string([]byte{drive, ':', '\\'}), true
}

func windowsIsLocalVolume(finalPath string, driveType uint32) bool {
	if _, ok := windowsVolumeRootFromFinalPath(finalPath); !ok {
		return false
	}
	switch driveType {
	case winDriveFixed, winDriveRemovable, winDriveRAMDisk:
		return true
	default:
		return false
	}
}

func windowsFSCTimeGran(fsName string, localVolume bool) time.Duration {
	if !localVolume {
		return 0
	}
	switch strings.ToUpper(strings.TrimSpace(fsName)) {
	case "NTFS", "REFS":
		return fsGranFineLocal
	case "FAT", "FAT32", "EXFAT":
		return fsGranTwoSecond
	default:
		return 0
	}
}
