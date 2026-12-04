//go:build !linux && !darwin

package directcdn

import (
	"net"
	"time"
)

func newBoundDialer(timeout time.Duration, _ string) *net.Dialer {
	return &net.Dialer{Timeout: timeout}
}
