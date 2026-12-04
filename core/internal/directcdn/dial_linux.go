//go:build linux

package directcdn

import (
	"errors"
	"net"
	"strings"
	"syscall"
	"time"
)

func newBoundDialer(timeout time.Duration, ifaceName string) *net.Dialer {
	d := &net.Dialer{Timeout: timeout}
	dev := strings.TrimSpace(ifaceName)
	if dev == "" {
		return d
	}
	d.Control = func(_, address string, c syscall.RawConn) error {
		host, _, _ := net.SplitHostPort(address)
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return nil
		}
		var sockErr error
		err := c.Control(func(fd uintptr) {
			sockErr = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, dev)
		})
		if err != nil {
			return nil
		}
		if sockErr != nil && (errors.Is(sockErr, syscall.EPERM) || errors.Is(sockErr, syscall.EACCES) || errors.Is(sockErr, syscall.ENODEV)) {
			return nil
		}
		return sockErr
	}
	return d
}
