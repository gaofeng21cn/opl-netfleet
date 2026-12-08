//go:build !darwin

package dataplane

import "errors"

func DiscoverPacketTunnelUtunFD() (int, string, error) {
	return -1, "", errors.New("utun discovery is only supported on darwin/ios")
}
