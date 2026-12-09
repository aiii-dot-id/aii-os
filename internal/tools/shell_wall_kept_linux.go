//go:build linux && !android

package tools

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/oswall"
)

func containerWritable(layers []oswall.Layer, dir string, viewWritable bool) bool {
	above, ok := effectiveLayer(layers, dir)
	if !ok {
		return viewWritable
	}
	return above.Source != "" && above.Write
}

func keptFilesTheShellCouldReplace(layers []oswall.Layer) []string {
	return keptFilesWritable(layers, false)
}

func keptFilesWritable(layers []oswall.Layer, viewWritable bool) []string {
	var out []string
	for _, l := range layers {
		if l.Source != "" {
			continue
		}
		info, err := os.Lstat(l.Path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if containerWritable(layers, filepath.Dir(l.Path), viewWritable) {
			out = append(out, l.Path)
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

func keptAbsentWritable(layers []oswall.Layer, viewWritable bool) []string {
	var out []string
	for _, l := range layers {
		if l.Source != "" || l.Path == "" {
			continue
		}
		if _, err := os.Lstat(l.Path); !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if containerWritable(layers, filepath.Dir(l.Path), viewWritable) {
			out = append(out, l.Path)
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

func keptFilesAKeptPlaceNames(kept []*firewall.Rule, files []string) []string {
	named := map[string]bool{}
	for _, r := range resolvedPlaces(kept) {
		if r.Path == processTable || r.ReadOpen {
			continue
		}
		for _, p := range stemPlaces(r) {
			named[p] = true
		}
	}
	var out []string
	for _, f := range files {
		if named[f] {
			out = append(out, f)
		}
	}
	return out
}

const (
	keptFileSaidOne     = "the shell did not run: the host keeps %s directly in a folder your shell may write, where a replacement of that file could be visible to your shell. Your operator is told."
	keptFileSaidSeveral = "the shell did not run: the host keeps these files directly in folders your shell may write: %s. A replacement of any of them could be visible to your shell there. Your operator is told."

	keptFileToldConfiguration = "The identity's shell does not run while %s lie directly in the identity's folder %s. With the identity stopped, move them into %s; a start does this itself when it can."

	keptFileToldOther = "The identity's shell does not run while the host keeps %s directly in a folder the shell may write, where a replacement of it could be visible to the shell. This version names no other place for it."

	keptFileToldConfigurationOne = "The identity's shell does not run while %s lies directly in the identity's folder %s. With the identity stopped, move it into %s; a start does this itself when it can."
	keptFileToldOtherSeveral     = "The identity's shell does not run while the host keeps these files directly in folders the shell may write: %s. A replacement of any of them could be visible to the shell. This version names no other place for them."

	keptAbsentSaidOne     = "the shell did not run: the host keeps %s in a folder your shell may write, and nothing is there yet to hide behind a mask. Create the file or remove the rule. Your operator is told."
	keptAbsentSaidSeveral = "the shell did not run: the host keeps these places in folders your shell may write, and nothing is there yet to hide behind a mask: %s. Create each file or remove its rule. Your operator is told."
	keptAbsentAlsoOne     = "The host also keeps %s in a folder your shell may write, and nothing is there yet to hide behind a mask. Create the file or remove the rule."
	keptAbsentAlsoSeveral = "The host also keeps these places in folders your shell may write, and nothing is there yet to hide behind a mask: %s. Create each file or remove its rule."
	keptAbsentToldOne     = "The identity's shell does not run while the host keeps %s in a folder the shell may write and nothing is there yet to hide behind a mask. Create the file or remove the rule."
	keptAbsentToldSeveral = "The identity's shell does not run while the host keeps these places in folders the shell may write and nothing is there yet to hide behind a mask: %s. Create each file or remove its rule."
)

const shellConfigurationFolderName = "config"

type keptReplaceable struct {
	files  []string
	absent []string
}

func (e *keptReplaceable) Error() string {
	var head string
	switch len(e.files) {
	case 0:
	case 1:
		head = fmt.Sprintf(keptFileSaidOne, e.files[0])
	default:
		head = fmt.Sprintf(keptFileSaidSeveral, strings.Join(e.files, ", "))
	}
	if len(e.absent) == 0 {
		return head
	}
	if head == "" {
		if len(e.absent) == 1 {
			return fmt.Sprintf(keptAbsentSaidOne, e.absent[0])
		}
		return fmt.Sprintf(keptAbsentSaidSeveral, strings.Join(e.absent, ", "))
	}
	if len(e.absent) == 1 {
		return head + " " + fmt.Sprintf(keptAbsentAlsoOne, e.absent[0])
	}
	return head + " " + fmt.Sprintf(keptAbsentAlsoSeveral, strings.Join(e.absent, ", "))
}

func (e *keptReplaceable) saidWhole() (code string, whole bool) {
	return ReasonShellKeptFileReplaceable, true
}

func keptAbsentLines(absent []string) []string {
	switch len(absent) {
	case 0:
		return nil
	case 1:
		return []string{fmt.Sprintf(keptAbsentToldOne, absent[0])}
	default:
		return []string{fmt.Sprintf(keptAbsentToldSeveral, strings.Join(absent, ", "))}
	}
}

func keptFileLines(home string, kept []*firewall.Rule, files []string) []string {
	home = firewall.ResolvePath(home)
	configuration := func(file string) bool {
		if filepath.Dir(file) != home {
			return false
		}
		for _, r := range resolvedPlaces(kept) {
			if r.ID != "sub.config" && r.ID != "sub.providers" {
				continue
			}
			for _, p := range stemPlaces(r) {
				if p == file {
					return true
				}
			}
		}
		return false
	}
	var ours, other []string
	for _, f := range files {
		if configuration(f) {
			ours = append(ours, filepath.Base(f))
		} else {
			other = append(other, f)
		}
	}
	var lines []string
	switch {
	case len(ours) == 1:
		lines = append(lines, fmt.Sprintf(keptFileToldConfigurationOne, ours[0], home, filepath.Join(home, shellConfigurationFolderName)))
	case len(ours) > 1:
		lines = append(lines, fmt.Sprintf(keptFileToldConfiguration, strings.Join(ours, ", "), home, filepath.Join(home, shellConfigurationFolderName)))
	}
	switch {
	case len(other) == 1:
		lines = append(lines, fmt.Sprintf(keptFileToldOther, other[0]))
	case len(other) > 1:
		lines = append(lines, fmt.Sprintf(keptFileToldOtherSeveral, strings.Join(other, ", ")))
	}
	return lines
}

func (r *Registry) ShellKeptFileLines() []string {
	t := r.shell
	if t == nil || t.wall == nil || !wallKeepsPlaces() {
		return nil
	}
	w, err := t.wall()
	if err != nil || w.none {
		return nil
	}
	stores, links, err := t.holderState().storePlan(t.sandbox)
	if err != nil {
		return nil
	}
	p := planWall(t.sandbox, w, stores, links)
	if p.err != nil || p.link != nil || (len(p.kept) == 0 && len(p.absent) == 0) {
		return nil
	}
	return append(keptFileLines(t.sandbox, w.kept, p.kept), keptAbsentLines(p.absent)...)
}

func (t *ShellTool) forgetPlan() { t.notePlanNow(false) }

func configurationFolderOf(kept []*firewall.Rule) string {
	for _, r := range resolvedPlaces(kept) {
		if r.ID == ShellConfigurationFolderPlace && !r.Stem {
			return r.Path
		}
	}
	return ""
}

func placeHiddenWhole(layers []oswall.Layer, dir string) bool {
	if dir == "" {
		return false
	}
	whole := false
	for _, l := range layers {
		switch {
		case l.Path == dir:
			if l.Source != "" || l.Mode == "" {
				return false
			}
			whole = true
		case oswall.Below(dir, l.Path) && l.Source != "":

			return false
		}
	}
	return whole
}

const shellConfigurationFolderFact = "Your shell reads nothing in the configuration's folder, whatever that folder holds."

func (r *Registry) shellHidesConfigurationFolder() string {
	if r.cfgHidden.Load() {
		return shellConfigurationFolderFact
	}
	return ""
}
