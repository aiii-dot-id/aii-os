//go:build !(darwin && !ios) && !(linux && !android) && !windows

package tools

import "os"

const shellWallDescription = ""

func behindWall(_ string, _ shellWall, bin string, argv []string) (string, []string, error) {
	return bin, argv, nil
}

func shellWallDescriptionNow(bool) string { return shellWallDescription }

func wallKeepsPlaces() bool { return false }

func wordCheckYields() bool { return false }

type shellHolder struct{}

func (shellHolder) end() {}

func (t *ShellTool) behindTheWall(w shellWall, _, bin string, argv []string) (string, []string, []*os.File, func(), error) {
	wbin, wargv, err := behindWall(t.sandbox, w, bin, argv)
	return wbin, wargv, nil, func() {}, err
}

func (t *ShellTool) endWall() { t.holder.end() }

const (
	shellDetachedAsked       = ""
	shellDetachedNote        = ""
	shellDetachedDescription = ""
)

func shellWallFloorClause() string {
	return "Your shell has no operating-system wall on this system and the shell's wall has no network rule"
}

func nativePluginFloorClause() string   { return unixNativePluginBrokerClause }
func nativePluginFloorSentence() string { return unixNativePluginBrokerSentence }
