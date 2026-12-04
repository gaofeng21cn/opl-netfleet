//go:build darwin

package directcdn

import (
	"errors"
	"net"
	"strings"
	"syscall"
	"time"
)

func newBoundDialer(timeout time.Duration, ifaceName, _ string) *net.Dialer {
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
		ifi, err := net.InterfaceByName(dev)
		if err != nil || ifi == nil || ifi.Index <= 0 {
			return nil
		}
		var sockErr error
		ctrlErr := c.Control(func(fd uintptr) {
			sockErr = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, syscall.IP_BOUND_IF, ifi.Index)
		})
		if ctrlErr != nil {
			return nil
		}
		if sockErr != nil && (errors.Is(sockErr, syscall.EPERM) || errors.Is(sockErr, syscall.EACCES)) {
			return nil
		}
		return sockErr
	}
	return d
}
