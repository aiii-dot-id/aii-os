package continuity

import "github.com/aiii-dot-id/aii-os/internal/escrow"

func TakeSuccessor(identityKeyPath string, recorded func(commitment string) (bool, error)) (*escrow.SuccessorClaim, error) {
	return escrow.TakeSuccessor(identityKeyPath, recorded)
}

func SetSuccessorAside(successorKeyFile []byte, identityKeyPath string, recorded func(commitment string) (bool, error)) (bool, error) {
	env, err := escrow.SuccessorEnvelope(successorKeyFile)
	if err != nil {
		return false, err
	}
	commitment, err := escrow.SuccessorCommitment(env)
	if err != nil {
		return false, err
	}
	if done, err := recorded(commitment); err != nil || done {
		return false, err
	}
	return escrow.SetSuccessorAside(successorKeyFile, identityKeyPath)
}
