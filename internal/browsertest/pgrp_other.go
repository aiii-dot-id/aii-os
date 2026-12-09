//go:build !windows && !(darwin && !ios) && !(linux && !android)

package browsertest

import "errors"

func processGroupMembers(int) ([]int, error) { return nil, errors.ErrUnsupported }
