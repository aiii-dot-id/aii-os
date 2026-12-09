package app

import "github.com/aiii-dot-id/aii-os/internal/ledger"

type birthRead struct {
	name string
	read bool
}

func birthReadFromScanner(scan *ledger.IdentityNameScanner) birthRead {
	name, read := scan.Result()
	return birthRead{name: name, read: read}
}
