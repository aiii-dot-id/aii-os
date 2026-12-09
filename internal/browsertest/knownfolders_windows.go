//go:build windows

package browsertest

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

func IsReparseOrSymlink(path string) (bool, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return false, os.ErrNotExist
		}
		return false, err
	}
	return attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0, nil
}

func CurrentWindowsTokenProfile() (WindowsTokenProfile, error) {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &tok); err != nil {
		return WindowsTokenProfile{}, fmt.Errorf("OpenProcessToken(TOKEN_QUERY): %w", err)
	}
	defer tok.Close()

	tu, err := tok.GetTokenUser()
	if err != nil {
		return WindowsTokenProfile{}, fmt.Errorf("GetTokenUser: %w", err)
	}
	if tu == nil || tu.User.Sid == nil {
		return WindowsTokenProfile{}, fmt.Errorf("GetTokenUser returned empty SID")
	}
	account, domain, _, err := tu.User.Sid.LookupAccount("")
	if err != nil {
		return WindowsTokenProfile{}, fmt.Errorf("LookupAccount(%s): %w", tu.User.Sid.String(), err)
	}
	profileDir, err := tok.GetUserProfileDirectory()
	if err != nil {
		return WindowsTokenProfile{}, fmt.Errorf("GetUserProfileDirectory: %w", err)
	}
	return WindowsTokenProfile{
		Domain:     domain,
		Account:    account,
		SID:        tu.User.Sid.String(),
		ProfileDir: profileDir,
	}, nil
}

func KnownProfileFolders() (map[string]string, error) {
	ids := []struct {
		name string
		id   *windows.KNOWNFOLDERID
	}{
		{"Profile", windows.FOLDERID_Profile},
		{"RoamingAppData", windows.FOLDERID_RoamingAppData},
		{"LocalAppData", windows.FOLDERID_LocalAppData},
	}
	out := make(map[string]string, len(ids))
	for _, entry := range ids {
		p, err := windows.KnownFolderPath(entry.id, windows.KF_FLAG_DEFAULT)
		if err != nil {
			return nil, fmt.Errorf("SHGetKnownFolderPath(%s): %w", entry.name, err)
		}
		out[entry.name] = p
	}
	return out, nil
}
