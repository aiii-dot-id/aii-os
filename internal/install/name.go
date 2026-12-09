package install

import (
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	uiNameMaxFileByte = 256
	uiNameMaxRunes    = 64
)

var ledgerRelPath = filepath.Join("data", "ledger.jsonl")

func displayName(slotDir string) (string, bool) {
	b, err := os.ReadFile(filepath.Join(slotDir, "data", "ui", "name"))
	if err != nil || len(b) > uiNameMaxFileByte {
		return "", false
	}
	line, _, _ := strings.Cut(string(b), "\n")
	line = strings.TrimSpace(line)
	if line == "" || utf8.RuneCountInString(line) > uiNameMaxRunes {
		return "", false
	}
	for _, r := range line {
		if r < 0x20 || r == 0x7f {
			return "", false
		}
		if (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			return "", false
		}
	}
	return line, true
}

func Births(root string, slots []int, born func(slotDir string) Birth) map[string]Birth {
	births := map[string]Birth{}
	named := map[string]string{}
	for _, n := range slots {
		slot := SlotName(n)
		b := born(filepath.Join(root, slot))
		births[slot] = b
		if b.Name != "" && LinkName(root, b.Name, n) == nil {
			named[b.Name] = slot
		}
	}
	dir := filepath.Join(root, ByName)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return births
	}
	for _, e := range entries {
		link := filepath.Join(dir, e.Name())
		target, err := os.Readlink(link)
		slot := filepath.Base(target)
		if err != nil || filepath.Dir(target) != ".." || !slotRE.MatchString(slot) {
			continue
		}
		if b, ok := births[slot]; named[e.Name()] != slot && (!ok || b.State != CouldNotTell) {
			_ = os.Remove(link)
		}
	}
	return births
}
