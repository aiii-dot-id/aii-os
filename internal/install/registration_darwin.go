//go:build darwin && !ios

package install

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
)

type RegistrationState struct {
	Label      string
	Slot       string
	Repaired   bool
	Kept       string
	HandEdited bool
	Disabled   bool
	Enable     string

	DisabledUnread string

	Unverified bool
}

var legacyProcessTypes = []string{"Background", agentProcessType}

var (
	registrationWait = 5 * time.Second
	plutilProgram    = "plutil"
	launchctlProgram = "launchctl"
)

var plistJSON = func(path string) ([]byte, error) {
	out, err := runWithin(time.Now().Add(registrationWait), plutilProgram, "-convert", "json", "-o", "-", path)
	return []byte(out), err
}

var printDisabled = func(domain string) (string, error) {
	return runWithin(time.Now().Add(registrationWait), launchctlProgram, "print-disabled", domain)
}

var (
	readBack     = atomicfile.ReadFile
	afterPublish func(path string) error
)

func CheckRegistration() (RegistrationState, error) {
	label := os.Getenv("XPC_SERVICE_NAME")
	if !strings.HasPrefix(label, Unit) {
		return RegistrationState{}, nil
	}
	st := RegistrationState{Label: label, Slot: strings.TrimPrefix(label, Unit)}
	domain := "gui/" + strconv.Itoa(os.Getuid())
	st.Enable = "launchctl enable " + domain + "/" + label
	if out, err := printDisabled(domain); err == nil {
		st.Disabled = markedDisabled(out, label)
	} else {
		st.DisabledUnread = err.Error()
	}
	home, err := operatorHome()
	if err != nil {
		return st, err
	}
	path := filepath.Join(home, agentDirRel, label+".plist")
	raw, err := atomicfile.ReadFile(path)
	if err != nil {
		return st, fmt.Errorf("read %s: %w", path, err)
	}
	js, err := plistJSON(path)
	if err != nil {
		return st, fmt.Errorf("read %s as a property list: %w", path, err)
	}
	var p map[string]any
	if err := json.Unmarshal(js, &p); err != nil {
		return st, fmt.Errorf("read %s as a property list: %w", path, err)
	}
	if _, ok := p["StandardErrorPath"]; ok {
		return st, nil
	}
	exe, dir, ok := legacyForm(p, label)
	if !ok {
		st.HandEdited = true
		return st, nil
	}

	if err := os.MkdirAll(filepath.Join(dir, "log"), 0o700); err != nil {
		return st, fmt.Errorf("create %s: %w", filepath.Join(dir, "log"), err)
	}

	kept := path + ".legacy"
	keptPublished, err := atomicfile.WriteReplace(kept, raw, 0o644)
	if keptPublished && err == nil && afterPublish != nil {
		err = afterPublish(kept)
	}
	if err != nil {
		if keptPublished {

			st.Kept = kept
			return st, fmt.Errorf("the old registration is kept at %s, and that copy is not proven durable: %w; the registration in force is unchanged", kept, err)
		}
		return st, fmt.Errorf("keep the old registration at %s: %w", kept, err)
	}
	if back, err := readBack(kept); err != nil || !bytes.Equal(back, raw) {
		return st, fmt.Errorf("the old registration kept at %s does not read back whole", kept)
	}
	st.Kept = kept
	want := []byte(agentPlist(label, exe, dir))
	published, err := atomicfile.WriteReplace(path, want, 0o644)
	if published && err == nil && afterPublish != nil {
		err = afterPublish(path)
	}
	if err != nil && !published {
		return st, fmt.Errorf("write %s: %w", path, err)
	}
	back, rerr := readBack(path)
	switch {
	case err != nil:
		st.Unverified = true
		return st, fmt.Errorf("the new registration is at %s and its write is not proven durable: %w", path, err)
	case rerr != nil:
		st.Unverified = true
		return st, fmt.Errorf("the new registration at %s does not read back: %w", path, rerr)
	case !bytes.Equal(back, want):
		st.Unverified = true
		return st, fmt.Errorf("the new registration at %s does not read back as written", path)
	}
	st.Repaired = true
	return st, nil
}

func legacyForm(p map[string]any, label string) (exe, dir string, ok bool) {
	keys := make([]string, 0, len(p))
	for k := range p {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, []string{"KeepAlive", "Label", "ProcessType", "ProgramArguments", "RunAtLoad", "WorkingDirectory"}) {
		return "", "", false
	}
	args, _ := p["ProgramArguments"].([]any)
	if len(args) != 3 || args[1] != "-dir" {
		return "", "", false
	}
	exe, _ = args[0].(string)
	dir, _ = args[2].(string)
	keep, _ := p["KeepAlive"].(map[string]any)
	pt, _ := p["ProcessType"].(string)
	if p["Label"] != label || p["WorkingDirectory"] != dir || p["RunAtLoad"] != true ||
		len(keep) != 1 || keep["SuccessfulExit"] != false || !slices.Contains(legacyProcessTypes, pt) {
		return "", "", false
	}

	self, err := os.Executable()
	if err != nil || !samePath(self, exe) {
		return "", "", false
	}
	if wd, err := os.Getwd(); err != nil || !samePath(wd, dir) {
		return "", "", false
	}
	return exe, dir, true
}

func markedDisabled(out, label string) bool {
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=>")
		if ok && strings.Trim(strings.TrimSpace(k), `"`) == label {
			v = strings.TrimSpace(v)
			return v == "disabled" || v == "true"
		}
	}
	return false
}
