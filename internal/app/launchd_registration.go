package app

import (
	"fmt"
	"strconv"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

const (
	launchdRepairedNotice = "launchd_stderr_repaired"
	launchdRepairedSaid   = "Your Mac now keeps this identity's start-up messages. That begins the next time it starts after you sign in."
	launchdHandEditedSaid = "To keep this identity's start-up messages, run: aii register %s"
	launchdFailedSaid     = "Your Mac's setting for starting this identity could not be updated to keep its start-up messages: %v. It is as it was."
	launchdDisabledSaid   = "Your Mac is set not to start this identity when you sign in. To start it at sign-in again, run: %s"
	launchdUnverifiedSaid = "Your Mac's setting for starting this identity was being updated to keep its start-up messages, and whether the new setting is whole is not known: %v. The old setting is kept at %s. To set it again in full, run: aii register %s. That restarts this identity."
	launchdUnreadSaid     = "Whether your Mac starts this identity when you sign in could not be read: %s."
)

var checkRegistration = install.CheckRegistration

func (a *App) tellTheOperatorHowItRuns() {
	a.remindRunAsRoot()
	a.checkLaunchdRegistration()
}

func (a *App) checkLaunchdRegistration() {
	if _, safe := a.SafeMode(); safe {
		return
	}
	st, err := checkRegistration()
	if st.Label == "" {
		return
	}
	now := strconv.FormatInt(time.Now().Unix(), 10)
	switch {
	case err != nil && st.Unverified:

		logsink.Warn("install.error", "the launchd registration %s was replaced and is not proven whole: %v; the old one is kept at %s", st.Label, err, st.Kept)
		a.noticeOperator("launchd_repair_unverified_"+now, fmt.Sprintf(launchdUnverifiedSaid, err, st.Kept, st.Slot))
	case err != nil:
		logsink.Warn("install.error", "the launchd registration %s could not be checked or repaired: %v", st.Label, err)
		a.noticeOperator("launchd_check_failed_"+now, fmt.Sprintf(launchdFailedSaid, err))
	}
	if st.DisabledUnread != "" {
		a.noticeOperator("launchd_disabled_unread_"+now, fmt.Sprintf(launchdUnreadSaid, st.DisabledUnread))
	}
	if st.Repaired {
		logsink.Info("install.end", "the launchd registration %s now keeps start-up messages; the old one is kept at %s", st.Label, st.Kept)
		a.noticeOperator(launchdRepairedNotice, launchdRepairedSaid)
	}
	if st.HandEdited {
		a.noticeOperator("launchd_stderr_hand_edited", fmt.Sprintf(launchdHandEditedSaid, st.Slot))
	}
	if st.Disabled {

		a.noticeOperator("launchd_disabled_"+strconv.FormatInt(time.Now().Unix(), 10), fmt.Sprintf(launchdDisabledSaid, st.Enable))
	}
}
