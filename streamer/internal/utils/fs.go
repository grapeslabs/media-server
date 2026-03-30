package utils

import (
	"errors"
	"strings"
	"syscall"
)

// IsNoSpaceErr returns true when the error indicates a full disk or no space left.
func IsNoSpaceErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.ENOSPC) {
		return true
	}
	le := strings.ToLower(err.Error())
	return strings.Contains(le, "no space") || strings.Contains(le, "enospc")
}
