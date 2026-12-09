package app

import "io/fs"

const (
	winAttrDirectory = 0x10
	winAttrDevice    = 0x40
)

func windowsFileStampFromMetadata(
	volSerial uint32,
	fileIndexHigh, fileIndexLow uint32,
	nlink uint32,
	size int64,
	mode fs.FileMode,
	lastWriteNano int64,
	changeTimeNano int64,
	fileAttrs uint32,
	byHandleErr error,
	basicInfoErr error,
	fsName string,
	volInfoErr error,
	finalPath string,
	finalPathErr error,
	driveType uint32,
) (fileStamp, bool, error) {
	if byHandleErr != nil {
		return fileStamp{}, false, byHandleErr
	}
	if fileAttrs&(winAttrDirectory|winAttrDevice) != 0 {
		return fileStamp{}, false, nil
	}
	s := fileStamp{
		size:      size,
		mode:      mode,
		mtimeNano: lastWriteNano,
	}
	if basicInfoErr != nil || changeTimeNano <= 0 {
		return s, true, nil
	}
	ino := (uint64(fileIndexHigh) << 32) | uint64(fileIndexLow)
	if volSerial != 0 && ino != 0 {
		s.dev = uint64(volSerial)
		s.ino = ino
		s.nlink = uint64(nlink)
		s.ctimeNano = changeTimeNano
		s.hasIdentity = true
		if volInfoErr == nil && finalPathErr == nil {
			localVol := windowsIsLocalVolume(finalPath, driveType)
			s.ctimeGran = windowsFSCTimeGran(fsName, localVol)
		}
	}
	return s, true, nil
}
