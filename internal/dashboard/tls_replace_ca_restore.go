package dashboard

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
)

var (
	rootRestoreWrite   = putBackRootFile
	rootRestoreRemove  = atomicfile.Remove
	rootRestoreSyncDir = atomicfile.SyncDir
	rootReadBack       = os.ReadFile
)

func putBackRootFile(path string, data []byte, perm os.FileMode) (bool, error) {
	return atomicfile.WriteReplace(path, data, perm)
}

func restoreRootPair(certPath, keyPath string, oldCertPEM, oldKeyPEM []byte, keyWasThere bool, cause error) (asFound bool, err error) {
	var writeErrs []error
	certNow, rerr := rootReadBack(certPath)
	certIsOld := rerr == nil && bytes.Equal(certNow, oldCertPEM)
	if !certIsOld {
		if _, werr := rootRestoreWrite(certPath, oldCertPEM, 0o644); werr != nil {
			writeErrs = append(writeErrs, fmt.Errorf("put back root cert %s: %w", certPath, werr))
		}
		certNow, rerr = rootReadBack(certPath)
		certIsOld = rerr == nil && bytes.Equal(certNow, oldCertPEM)
	}
	if certIsOld {
		if keyWasThere {
			if cur, rerr := rootReadBack(keyPath); rerr != nil || !bytes.Equal(cur, oldKeyPEM) {
				if _, werr := rootRestoreWrite(keyPath, oldKeyPEM, 0o600); werr != nil {
					writeErrs = append(writeErrs, fmt.Errorf("put back root key %s: %w", keyPath, werr))
				}
			}
		} else if _, lerr := os.Lstat(keyPath); lerr == nil {

			if rerr := rootRestoreRemove(keyPath); rerr != nil {
				writeErrs = append(writeErrs, fmt.Errorf("remove new root key %s: %w", keyPath, rerr))
			} else if serr := rootRestoreSyncDir(filepath.Dir(keyPath)); serr != nil {
				writeErrs = append(writeErrs, fmt.Errorf("sync %s after removing the new root key: %w", filepath.Dir(keyPath), serr))
			}
		}
	}
	return rootAfterFailedReplace(certPath, keyPath, oldCertPEM, oldKeyPEM, keyWasThere, cause, writeErrs)
}

func rootAfterFailedReplace(certPath, keyPath string, oldCertPEM, oldKeyPEM []byte, keyWasThere bool, cause error, writeErrs []error) (bool, error) {
	certNow, cerr := rootReadBack(certPath)
	keyNow, kerr := rootReadBack(keyPath)
	keyAbsent := errors.Is(kerr, fs.ErrNotExist)
	written := errors.Join(writeErrs...)
	with := func(state string) error {
		if written != nil {
			return errors.Join(cause, errors.New(state), written)
		}
		return errors.Join(cause, errors.New(state))
	}
	dir := filepath.Dir(certPath)
	switch {
	case errors.Is(cerr, fs.ErrNotExist):
		return false, with("the local root certificate is missing, so the root found before the replace is gone. " + rootCertMissingRecovery)
	case cerr != nil:
		return false, with(fmt.Sprintf("the local root certificate could not be read back to tell what is in place now: %v. %s", cerr, rootCertUnreadableRecovery(dir)))
	case kerr != nil && !keyAbsent:
		return false, with(fmt.Sprintf("the local root key could not be read back to tell whether it is the certificate's pair: %v. %s", kerr, rootKeyUnreadableRecovery(dir)))
	case bytes.Equal(certNow, oldCertPEM) && ((keyWasThere && !keyAbsent && bytes.Equal(keyNow, oldKeyPEM)) || (!keyWasThere && keyAbsent)):
		if written != nil {
			return false, with("the local root found before the replace is in place again, but writing it back reported an error, so it is not proven to survive a crash. This warning alone does not require another replace. If a later start reports a new root, install it on each device that connects")
		}
		return true, fmt.Errorf("%w; the local root found before the replace was left in place", cause)
	case !keyAbsent && rootPEMPairMatches(certNow, keyNow):
		return false, with("a new local root and its key are in place and correspond: the root has changed although the replace reported failure, and the root found before it was not put back. Install the new local root on each device that connects")
	case keyAbsent:
		return false, with("the local root key is missing, and the root found before the replace could not be put back. " + rootMismatchRecovery(dir))
	default:
		return false, with("the local root certificate and key in place do not correspond, and the root found before the replace could not be put back. " + rootMismatchRecovery(dir))
	}
}

func replaceCACommand(dir string) string {
	return "aii dashboard-replace-ca -tls-dir " + quoteReplaceCAShellArg(dir, runtime.GOOS)
}

func rootMismatchRecovery(dir string) string {
	return "The dashboard's next start will mint a new local root, and move this certificate aside to a file whose name begins dashboard-ca.crt.replaced- if it can. " +
		"To recover now instead, fix what made the writes fail and run:\n" + replaceCACommand(dir) +
		"\nEither way, install the new local root on each device that connects."
}

const rootCertMissingRecovery = "A replace cannot run without the certificate. " +
	"The dashboard's next start will mint a new local root; install it on each device that connects."

func rootCertUnreadableRecovery(dir string) string {
	return "While the certificate cannot be read, the dashboard will not start and mints nothing. " +
		"To recover, make it readable again and run:\n" + replaceCACommand(dir) +
		"\nThen install the new local root on each device that connects."
}

func rootKeyUnreadableRecovery(dir string) string {
	return fmt.Sprintf("Until the key can be read, the dashboard keeps serving its current certificate only while that certificate and its key work for this computer, it chains to the root in place, and neither the certificate nor the root expires within %d days; otherwise it will not start, because renewing needs the key. ", int(renewHeadroom/(24*time.Hour))) +
		"To recover, make the key readable again and run:\n" + replaceCACommand(dir) +
		"\nThen install the new local root on each device that connects."
}

func rootPEMPairMatches(certPEM, keyPEM []byte) bool {
	cb, _ := pem.Decode(certPEM)
	kb, _ := pem.Decode(keyPEM)
	if cb == nil || kb == nil {
		return false
	}
	c, err := x509.ParseCertificate(cb.Bytes)
	if err != nil {
		return false
	}
	k, err := x509.ParseECPrivateKey(kb.Bytes)
	if err != nil {
		return false
	}
	pub, ok := c.PublicKey.(*ecdsa.PublicKey)
	return ok && pub.Equal(&k.PublicKey)
}
