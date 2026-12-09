package tools

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

const storeEntriesTold = 10000

func isLink(fi os.FileInfo) bool {
	return fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0
}

func (h *shellHolder) keepStores(inLow func(p string, secret bool) bool) error {
	stores, browser, err := accountCredentialStores()
	if err != nil {
		return fmt.Errorf("%s: %w", wallStoreNoList, err)
	}
	done := map[string]bool{}
	for _, listed := range stores {
		fi, err := os.Lstat(listed)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("%s: %s: %w", wallStoreNoLabel, listed, err)
		}
		target := listed
		if isLink(fi) {
			target = firewall.ResolvePath(listed)
			tfi, terr := os.Lstat(target)
			switch {
			case terr != nil:
				return fmt.Errorf("%s: %s: %w", wallStoreLink, listed, terr)
			case strings.EqualFold(target, listed) || isLink(tfi):
				return fmt.Errorf("%s: %s: it does not lead to a file or a folder", wallStoreLink, listed)
			}
			fi = tfi
		}
		named := storeNamed(listed, target)
		key := strings.ToLower(target)
		if done[key] {
			continue
		}
		done[key] = true
		if !fi.IsDir() {
			if inLow(target, true) {
				if inLow(target, false) {
					return errors.New(wallStoreInWritableFolder(named))
				}
				return errors.New(wallStoreInReadableFolder(named))
			}
			if err := h.label(target, fileperm.LabelKept, false); err != nil {
				return fmt.Errorf("%s: %s: %w", wallStoreNoLabel, named, err)
			}
			continue
		}
		if browser[listed] {

			if err := h.label(target, fileperm.LabelKept, true); err != nil {
				return fmt.Errorf("%s: %s: %w", wallStoreNoLabel, named, err)
			}
			continue
		}
		kept, err := fileperm.HasLabel(target, fileperm.LabelKept)
		if err == nil && !kept {
			err = fileperm.SetLabel(target, fileperm.LabelKept)
		}
		if err != nil {
			return fmt.Errorf("%s: %s: %w", wallStoreNoLabel, named, err)
		}
		h.labelled[target] = fileperm.LabelKept
		entries, err := fileperm.CoverTree(target)
		if err != nil {
			var entry *fileperm.CoverError
			if errors.As(err, &entry) {
				return fmt.Errorf("%s: %s: %s: %w", wallStoreEntry, named, entry.Path, entry.Err)
			}
			return fmt.Errorf("%s: %s: %w", wallStoreEntry, named, err)
		}
		if entries > storeEntriesTold {
			h.tell("store entries "+target, "the shell's wall looks at each of the %d entries inside your credential location %s before every shell call", entries, named)
		}
		if inLow(target, false) {
			if _, ok := h.held[target]; !ok {
				hd, err := fileperm.Hold(target)
				if err != nil {
					return fmt.Errorf("%s: %s: %w", wallStoreNoLabel, named, err)
				}
				h.held[target] = hd
			}
		}
	}
	return nil
}
