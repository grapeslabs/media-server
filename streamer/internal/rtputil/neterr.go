package rtputil

import (
	"net"
	"strings"
)

// IsNetErrorTemporary checks if a network error is transient or retryable.
func IsNetErrorTemporary(err error) bool {
	if err == nil {
		return false
	}
	if nerr, ok := err.(net.Error); ok {
		return nerr.Temporary() || nerr.Timeout()
	}
	lerr := strings.ToLower(err.Error())
	if strings.Contains(lerr, "no readers") ||
		strings.Contains(lerr, "invalid argument") ||
		strings.Contains(lerr, "write queue is full") ||
		strings.Contains(lerr, "queue is full") {
		return true
	}
	return false
}

// IsNoReadersErr reports whether the error indicates no RTSP readers.
func IsNoReadersErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no readers")
}
