//go:build darwin

package dataplane

/*
#include <stdint.h>
#include <string.h>
#include <sys/socket.h>

#ifndef AF_SYSTEM
#define AF_SYSTEM 32
#endif
#ifndef SYSPROTO_CONTROL
#define SYSPROTO_CONTROL 2
#endif
#ifndef UTUN_OPT_IFNAME
#define UTUN_OPT_IFNAME 2
#endif

static int nf_find_utun_fd(char *out_name, int out_cap) {
	struct sockaddr_storage ss;
	char ifname[64];
	for (int fd = 0; fd < 1024; fd++) {
		socklen_t sslen = sizeof(ss);
		memset(&ss, 0, sizeof(ss));
		if (getsockname(fd, (struct sockaddr *)&ss, &sslen) != 0) {
			continue;
		}
		if (ss.ss_family != AF_SYSTEM) {
			continue;
		}
		socklen_t iflen = sizeof(ifname);
		memset(ifname, 0, sizeof(ifname));
		if (getsockopt(fd, SYSPROTO_CONTROL, UTUN_OPT_IFNAME, ifname, &iflen) != 0) {
			continue;
		}
		if (strncmp(ifname, "utun", 4) == 0) {
			if (out_name != NULL && out_cap > 0) {
				strncpy(out_name, ifname, (size_t)(out_cap - 1));
				out_name[out_cap - 1] = '\0';
			}
			return fd;
		}
	}
	return -1;
}
*/
import "C"

import (
	"errors"
	"unsafe"
)

// DiscoverPacketTunnelUtunFD scans open kernel-control sockets using public Darwin
// socket options (SYSPROTO_CONTROL / UTUN_OPT_IFNAME) to locate the utun file
// descriptor allocated for NEPacketTunnelProvider without private Objective-C KVC.
func DiscoverPacketTunnelUtunFD() (int, string, error) {
	var buf [64]C.char
	fd := int(C.nf_find_utun_fd(&buf[0], C.int(len(buf))))
	if fd < 0 {
		return -1, "", errors.New("no active utun file descriptor found in process")
	}
	return fd, C.GoString((*C.char)(unsafe.Pointer(&buf[0]))), nil
}
