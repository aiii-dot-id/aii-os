package updates

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
)

var (
	executablePath            = os.Executable
	runningImageMatchesTarget func(target) (bool, error)
	syncDirFunc               = atomicfile.SyncDir
	writeFailedFile           = writeFileAtomic
	writeRecordFile           = func(path string, data []byte, perm os.FileMode) (bool, error) {
		return atomicfile.WriteReplace(path, data, perm)
	}
	readImageHash = imageHash
)

func checkRunningImage(tgt target, enforceReal bool) (bool, error) {
	if runningImageMatchesTarget != nil {
		return runningImageMatchesTarget(tgt)
	}
	if !enforceReal {
		return true, nil
	}
	return osRunningImageMatchesTarget(tgt)
}

type bootSessionKey struct {
	dataDir    string
	targetPath string
}

type bootSession struct {
	swapID     string
	targetHash string
	uncertain  bool
}

var (
	bootSessionsMu sync.Mutex
	bootSessions   = map[bootSessionKey]bootSession{}
)

func bootSessionKeyOf(dataDir, targetPath string) bootSessionKey {
	if owner, err := ownerOf(dataDir); err == nil && owner != "" {
		dataDir = owner
	}
	return bootSessionKey{dataDir: dataDir, targetPath: targetPath}
}

func recordBootSession(dataDir, targetPath string, s bootSession) {
	bootSessionsMu.Lock()
	bootSessions[bootSessionKeyOf(dataDir, targetPath)] = s
	bootSessionsMu.Unlock()
}

func lookupBootSession(dataDir, targetPath string) (bootSession, bool) {
	bootSessionsMu.Lock()
	s, ok := bootSessions[bootSessionKeyOf(dataDir, targetPath)]
	bootSessionsMu.Unlock()
	return s, ok
}

func newSwapID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ""
	}
	return hex.EncodeToString(b[:])
}

type bootMarkerPayload struct {
	SwapID    string `json:"swap_id,omitempty"`
	NewSHA256 string `json:"new_sha256,omitempty"`
}

func bootMarkerCovers(markerPath string, tgt target, pend updatePending) (bool, error) {
	raw, err := atomicfile.ReadFile(markerPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && statRefusal(markerPath, err) == nil {
			return false, nil
		}
		return false, err
	}
	if bytes.Equal(raw, []byte("ok")) || bytes.Equal(raw, []byte("ok\n")) {

		return true, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return false, fmt.Errorf("boot marker %s is empty", markerPath)
	}
	var m bootMarkerPayload
	if err := json.Unmarshal(trimmed, &m); err != nil {
		return false, fmt.Errorf("boot marker %s is malformed: %w", markerPath, err)
	}
	diskHash, err := imageHash(tgt.path)
	if err != nil {
		return false, fmt.Errorf("hash %s to validate boot marker: %w", tgt.path, err)
	}
	if m.NewSHA256 == "" || m.NewSHA256 != diskHash {
		return false, nil
	}
	if pend.SwapID != "" {
		if m.SwapID == pend.SwapID {
			return true, nil
		}

		if pend.BackupSHA256 != "" && diskHash == pend.BackupSHA256 && m.NewSHA256 == pend.BackupSHA256 {
			return true, nil
		}
		return false, nil
	}
	if pend.NewSHA256 == "" || m.NewSHA256 == pend.NewSHA256 || (pend.BackupSHA256 != "" && m.NewSHA256 == pend.BackupSHA256) {
		return true, nil
	}
	return false, nil
}
