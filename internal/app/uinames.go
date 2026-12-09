package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/aiii-dot-id/aii-os/internal/interaction"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

const (
	uiNameFileName    = "name"
	uiNameMaxFileByte = 256
	uiNameMaxRunes    = 64
)

func (a *App) resolveDisplayName() string {
	name, _ := a.displayName()
	return name
}

func (a *App) displayName() (name string, unread bool) {
	unread = !a.birth.read
	if a.store != nil {
		n, ok := a.store.IdentityName()
		if !ok {

			return "", true
		}
		if n != "" {

			return n, unread
		}
		if a.birth.read && a.birth.name != "" {

			return a.birth.name, false
		}
		if unread {

			return "", true
		}
		if f, ok := a.uiNameFromFile(); ok {
			return f, false
		}
		return "", false
	}
	if a.birth.read {
		if a.birth.name != "" {
			return a.birth.name, false
		}
		if f, ok := a.uiNameFromFile(); ok {
			return f, false
		}
		return "", false
	}

	if _, safe := a.SafeMode(); safe {
		return "", true
	}
	if f, ok := a.uiNameFromFile(); ok {
		return f, unread
	}
	return "", unread
}

func (a *App) uiNameFromFile() (string, bool) {
	f, err := openUINameRegularFile(filepath.Join(a.uiOverlayDir(), uiNameFileName))
	if err != nil {
		return "", false
	}
	defer f.Close()
	return readUINameBounded(f)
}

func readUINameBounded(r io.Reader) (string, bool) {
	b, err := io.ReadAll(io.LimitReader(r, uiNameMaxFileByte+1))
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

func (a *App) setComposerName() {
	if !a.birth.read {
		copyName, _ := a.store.IdentityName()
		a.composer.SetNameUnverified(copyName, a.walkVerified)
		return
	}
	a.composer.SetName(a.birth.name)
	a.composer.SetLiveName(a.recordedName)
}

func (a *App) recordedName() (string, bool) {
	if a.store != nil {
		n, ok := a.store.IdentityName()
		if !ok {
			return "", false
		}
		if n != "" {
			return n, true
		}
		if a.birth.read && a.birth.name != "" {
			return a.birth.name, true
		}
		return "", a.birth.read
	}
	return a.birth.name, a.birth.read
}

func uiNameSupersededKey(recName, fileName string) string {
	sum := sha256.Sum256([]byte(recName + "\x00" + fileName))
	return hex.EncodeToString(sum[:8])
}

func (a *App) supersededUIName() (recName, fileName, key string, differs bool) {
	if a.store == nil || !a.birth.read {
		return "", "", "", false
	}
	rec, ok := a.store.IdentityName()
	if !ok || rec == "" {
		return "", "", "", false
	}
	file, fok := a.uiNameFromFile()
	if !fok || file == rec {
		return "", "", "", false
	}
	return rec, file, uiNameSupersededKey(rec, file), true
}

func (a *App) maybeNotifySupersededUINameFile() {
	rec, file, key, differs := a.supersededUIName()
	if !differs {
		return
	}
	a.notifySupersededUINameOperator(rec, file, key)
}

func (a *App) notifySupersededUINameOperator(rec, file, key string) {
	noticeID := "ui_name_superseded_" + key
	if told, lerr := a.store.OutboxIDsUnder(noticeID); lerr == nil && slices.Contains(told, noticeID) {
		return
	}

	text := fmt.Sprintf(
		"The name file data/ui/name holds %q, which is superseded by the recorded name %q (the recorded name takes precedence over data/ui/name). "+
			"To change the recorded name, agree on the new name in conversation and have the identity record it via commit relationship.upsert with identity_name, or remove data/ui/name to clear the unused file.",
		file, rec,
	)
	if _, err := a.store.AddOutboxNoticeOnce(noticeID, "operator", "", text, nil); err != nil {
		var held *interaction.Error
		if errors.As(err, &held) && held.Code == "INTERACTION_CONFLICT" {
			return
		}
		logsink.Warn("outbox.error", "enqueue superseded data/ui/name operator notice: %v", err)
	}
}

func (a *App) appendUINameSupersededNotice(parts *[]string) {
	a.composedUINameKey, a.composedUINameText = "", ""
	rec, file, key, differs := a.supersededUIName()
	if !differs {
		return
	}
	a.notifySupersededUINameOperator(rec, file, key)
	told, err := a.store.UINameNoticeTold(key)
	if err != nil {
		logsink.Warn("store.error", "check superseded data/ui/name told state: %v", err)
		return
	}
	if told {
		return
	}
	text := fmt.Sprintf(
		"### Display name file superseded\nYour file data/ui/name holds %q, which is superseded by your recorded name %q (your recorded name takes precedence over data/ui/name). "+
			"To record a different name in Ring 1, agree with your operator in conversation and call commit relationship.upsert with identity_name, or remove data/ui/name.",
		file, rec,
	)
	a.composedUINameKey, a.composedUINameText = key, text
	*parts = append(*parts, text)
}
