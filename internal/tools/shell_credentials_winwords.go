package tools

import "strings"

const (
	wallStoreNoList = "the places where your account keeps credentials could not be worked out, so the wall cannot protect them, and the shell does not run"

	wallStoreNoLabel = "your credential location could not be labelled, so the wall cannot protect it, and the shell does not run"

	wallStoreLink = "your credential location is a link the wall could not follow, so the wall cannot protect what it leads to, and the shell does not run"

	wallStoreEntry = "the wall could not make sure of everything inside your credential location, so it cannot protect it, and the shell does not run"
)

func wallStoreInWritableFolder(named string) string {
	return "the shell may write the folder that holds your credential file " + named + ", so the wall cannot protect it, and the shell does not run until the file is moved or the folder is no longer granted"
}

func wallStoreInReadableFolder(named string) string {
	return "the shell may read the folder that holds your credential file " + named + ", and a file put in its place there would be readable, so the wall cannot protect it, and the shell does not run until the file is moved"
}

func storeNamed(listed, target string) string {
	if target == "" || strings.EqualFold(listed, target) {
		return listed
	}
	return listed + " (a link that leads to " + target + ")"
}
