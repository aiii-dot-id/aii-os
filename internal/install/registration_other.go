//go:build !darwin || ios

package install

type RegistrationState struct {
	Label          string
	Slot           string
	Repaired       bool
	Kept           string
	HandEdited     bool
	Disabled       bool
	Enable         string
	DisabledUnread string
	Unverified     bool
}

func CheckRegistration() (RegistrationState, error) { return RegistrationState{}, nil }
