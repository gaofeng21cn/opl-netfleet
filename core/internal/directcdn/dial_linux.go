//go:build linux

package directcdn

import (
	"errors"
	"net"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func newBoundDialer(timeout time.Duration, ifaceName, bypassMark string) *net.Dialer {
	d := &net.Dialer{Timeout: timeout}
	dev := strings.TrimSpace(ifaceName)
	markText := strings.TrimSpace(bypassMark)
	markValue := uint64(0)
	if markText != "" {
		if slash := strings.IndexByte(markText, '/'); slash >= 0 {
			markText = markText[:slash]
		}
		parsed, err := strconv.ParseUint(markText, 0, 32)
		if err == nil {
			markValue = parsed
		}
	}
	if dev == "" && markValue == 0 {
		return d
	}
	d.Control = func(_, address string, c syscall.RawConn) error {
		host, _, _ := net.SplitHostPort(address)
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return nil
		}
		var sockErr error
		err := c.Control(func(fd uintptr) {
			if dev != "" {
				sockErr = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, dev)
				if sockErr != nil {
					return
				}
			}
			if markValue != 0 {
				sockErr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_MARK, int(markValue))
			}
		})
		if err != nil {
			return nil
		}
		if sockErr != nil && (errors.Is(sockErr, syscall.EPERM) || errors.Is(sockErr, syscall.EACCES) ||
			errors.Is(sockErr, syscall.ENODEV) || errors.Is(sockErr, syscall.EINVAL)) {
			return nil
		}
		return sockErr
	}
	return d
}
