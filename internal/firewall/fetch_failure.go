package firewall

import (
	"context"
	"errors"
	"net"
	"syscall"
)

func FetchFailure(err error) string {
	var rr *RedirectRefused
	switch {
	case errors.As(err, &rr):
		return "a redirect was refused: " + redirectReason(rr.Err)
	case errors.Is(err, ErrEgressBlocked):
		return "the egress guard refused it: the address is not one this fetch may reach"
	}
	if r := commonReason(err); r != "" {
		return r
	}
	return "the request failed before an answer could be read"
}

func redirectReason(err error) string {
	switch {
	case errors.Is(err, ErrEgressBlocked):
		return "its target is not an address this fetch may reach"
	case errors.Is(err, errUnparseableURL):
		return "its target is not a well-formed http or https address"
	}
	if r := commonReason(err); r != "" {
		return r
	}
	return "its target did not pass the egress guard"
}

func commonReason(err error) string {
	var ne net.Error
	var op *net.OpError
	switch {
	case errors.Is(err, context.Canceled):
		return "the request was cancelled before it was answered"
	case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout():
		return "the request timed out before it was answered"
	case errors.Is(err, ErrTooManyRedirects):
		return "the page redirected too many times"
	case errors.As(err, &op):
		switch {
		case errors.Is(op.Err, syscall.ECONNREFUSED):
			return "the connection was refused"
		case errors.Is(op.Err, syscall.ECONNRESET):
			return "the connection was reset"
		case errors.Is(op.Err, syscall.ENETUNREACH) || errors.Is(op.Err, syscall.EHOSTUNREACH):
			return "the network or the host could not be reached"
		}
		return "the connection failed"
	}
	return ""
}
