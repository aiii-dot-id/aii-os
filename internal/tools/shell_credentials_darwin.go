//go:build darwin && !ios

package tools

import (
	"os"
	"os/user"
	"strconv"
)

func operatorCredentialStores(platform string) ([]string, error) {
	id := strconv.Itoa(os.Geteuid())
	account, err := user.LookupId(id)
	if err != nil {
		return nil, &storeRefusal{cause: storeNoAccount, data: id, err: err}
	}
	if account.Uid != id {
		return nil, &storeRefusal{cause: storeOtherAccount, data: id}
	}
	return credentialStorePaths(platform, account.HomeDir, os.Getenv)
}
